// Warden workdir guard plugin. Loaded only for TUI sessions.
//
// The engine's native external_directory permission checks lexical paths.
// This thin guard resolves symlinks (and symlinked ancestors) for file tools
// that look inside the allowlisted tree and requests the same formal TUI
// confirmation when the real target escapes it.

import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const FILE_TOOLS = new Set([
  "read",
  "write",
  "edit",
  "grep",
  "glob",
  "list",
  "ls",
  "find",
  "patch",
  "apply_patch",
  "multiedit",
]);

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function unwrapData(value) {
  if (value && typeof value === "object" && "data" in value) return value.data;
  return value;
}

function loadState(cached) {
  const statePath = process.env.WARDEN_PERMISSION_STATE;
  if (!statePath) return cached;
  try {
    const raw = fs.readFileSync(statePath, "utf8");
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed.workdir === "string") {
      parsed.dirs = Array.isArray(parsed.dirs) ? parsed.dirs : [];
      parsed.files = Array.isArray(parsed.files) ? parsed.files : [];
      return parsed;
    }
  } catch {}
  return cached;
}

function under(target, dir) {
  const rel = path.relative(dir, target);
  return rel === "" || (!rel.startsWith(".." + path.sep) && rel !== ".." && !path.isAbsolute(rel));
}

function allowed(state, target) {
  if (!state) return false;
  return state.dirs.some((dir) => under(target, dir)) || state.files.includes(target);
}

function expandHome(value) {
  if (value === "~") return os.homedir();
  if (value.startsWith("~/")) return path.join(os.homedir(), value.slice(2));
  return value;
}

function resolveLexical(state, raw) {
  let value = expandHome(String(raw || "").trim());
  if (!value) return "";
  // Expand simple leading environment variables.
  value = value.replace(/\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)/g, (m, a, b) => {
    const v = process.env[a || b];
    return v === undefined ? m : v;
  });
  if (value.includes("\u0000")) return "";
  const wildcard = value.search(/[*?[\]]/);
  if (wildcard >= 0) {
    // Guard only the concrete directory prefix before the first glob.
    const prefix = value.slice(0, wildcard);
    const slash = prefix.lastIndexOf("/");
    value = slash >= 0 ? prefix.slice(0, slash) || "/" : ".";
  }
  const joined = path.isAbsolute(value) ? value : path.resolve(state.workdir, value);
  return path.resolve(joined);
}

function resolveReal(target) {
  let cur = path.resolve(target);
  const suffix = [];
  for (;;) {
    try {
      const real = fs.realpathSync(cur);
      return suffix.length ? path.join(real, ...suffix.reverse()) : real;
    } catch (err) {
      const code = err && err.code;
      if (code === "ENOENT" || code === "ENOTDIR") {
        const parent = path.dirname(cur);
        if (parent === cur) return path.resolve(target);
        suffix.push(path.basename(cur));
        cur = parent;
        continue;
      }
      return path.resolve(target);
    }
  }
}

function collectArgs(value, key, out) {
  if (typeof value === "string") {
    if (value.trim()) out.push(value);
    return;
  }
  if (Array.isArray(value)) {
    for (const item of value) collectArgs(item, key, out);
  }
}

function extractPaths(toolName, args) {
  if (!args || typeof args !== "object") return [];
  const out = [];
  const keys = new Set([
    "path",
    "filePath",
    "file_path",
    "filepath",
    "file",
    "directory",
    "dir",
    "cwd",
    "target",
    "paths",
    "files",
  ]);
  for (const [key, value] of Object.entries(args)) {
    if (keys.has(key)) {
      collectArgs(value, key, out);
      continue;
    }
    if ((toolName === "glob" || toolName === "find" || toolName === "grep") && key === "pattern") {
      if (typeof value === "string") {
        const trimmed = value.trim();
        if (trimmed.startsWith("/") || trimmed.startsWith("~") || trimmed.includes("..")) {
          collectArgs(value, key, out);
        }
      }
    }
  }
  return out;
}

async function askPermission(ctx, toolCtx, paths) {
  const sessionID = toolCtx.sessionID;
  const described = paths.join(", ");
  const created = unwrapData(
    await ctx.session.form.create({
      sessionID,
      title: "Permission required",
      metadata: {
        kind: "permission",
        action: "external_directory",
        resources: paths,
        save: paths,
        guard: "workdir",
      },
      fields: [
        {
          key: "decision",
          title: "External access",
          description: "Allow access to " + described + "?",
          type: "string",
          required: true,
          options: [
            { value: "allow", label: "Confirm" },
            { value: "deny", label: "Deny" },
          ],
          custom: false,
        },
      ],
    })
  );
  if (!created || !created.id) {
    throw new Error("Permission prompt could not be created");
  }
  const signal = toolCtx.signal;
  for (;;) {
    if (signal && signal.aborted) {
      try {
        await ctx.session.form.cancel({ sessionID, formID: created.id, message: "cancelled" });
      } catch {}
      throw new Error("Permission request cancelled");
    }
    const detail = unwrapData(await ctx.session.form.get({ sessionID, formID: created.id }));
    const state = detail && detail.state ? detail.state : undefined;
    if (state && state.status === "answered") {
      const answer = state.answer || {};
      if (String(answer.decision || "") === "allow") return;
      throw new Error("Permission denied: access to " + described + " was not granted");
    }
    if (state && state.status === "cancelled") {
      throw new Error(state.message || "Permission denied");
    }
    await sleep(100);
  }
}

export default {
  id: "warden.workdir-guard",
  setup: async (ctx) => {
    let cached = null;
    await ctx.tool.transform((tools) => {
      const defs = typeof tools.list === "function" ? tools.list() : [];
      for (const def of defs) {
        const name = def && def.name;
        if (!name) continue;
        const lower = String(name).toLowerCase();
        if (!FILE_TOOLS.has(lower)) continue;
        if (def.execute && def.execute.__wardenWorkdirGuard) continue;
        tools.update(name, (tool) => {
          const original = tool.execute;
          if (typeof original !== "function" || original.__wardenWorkdirGuard) return;
          const wrapped = async (args, toolCtx) => {
            cached = loadState(cached);
            if (!cached || cached.mode !== "guarded") return await original(args, toolCtx);
            const rawPaths = extractPaths(lower, args);
            if (rawPaths.length === 0) return await original(args, toolCtx);
            const escapes = [];
            for (const raw of rawPaths) {
              const lexical = resolveLexical(cached, raw);
              if (!lexical) continue;
              // Lexical external paths are handled by the engine's native
              // external_directory permission request.
              if (!allowed(cached, lexical)) continue;
              const real = resolveReal(lexical);
              if (allowed(cached, real)) continue;
              if (!escapes.includes(real)) escapes.push(real);
            }
            if (escapes.length > 0) {
              await askPermission(ctx, toolCtx, escapes);
            }
            return await original(args, toolCtx);
          };
          wrapped.__wardenWorkdirGuard = true;
          tool.execute = wrapped;
        });
      }
    });
  },
};
