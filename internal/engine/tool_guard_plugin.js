// Warden tool guard plugin. Wraps engine tools with an execution timeout and
// conservative retry for read-only/idempotent tools so internal processes
// cannot stall a session forever.

function envNumber(name) {
  const raw = process.env[name];
  if (!raw) return 0;
  const n = Number.parseInt(raw, 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

function formatDuration(ms) {
  if (ms % 60000 === 0) return ms / 60000 + "m";
  if (ms % 1000 === 0) return ms / 1000 + "s";
  return ms + "ms";
}

class ToolTimeoutError extends Error {
  constructor(name, timeoutMs) {
    super("tool " + name + " timed out after " + formatDuration(timeoutMs));
    this.name = "ToolTimeoutError";
  }
}

function isRetryableTool(name) {
  const n = String(name || "").toLowerCase();
  if (["read", "grep", "glob", "list", "ls", "cat", "find", "webfetch", "websearch", "fetch", "http", "request", "skill"].includes(n)) {
    return true;
  }
  return /(^|[._-])(read|list|get|find|search|snapshot|tabs)([._-]|$)/.test(n);
}

function shouldRetryError(err) {
  if (!err) return false;
  if (err.name === "ToolTimeoutError" || err.name === "AbortError") return err.name === "ToolTimeoutError";
  const message = String(err.message || err);
  return /timeout|timed out|econnreset|econnrefused|eai_again|temporarily unavailable|rate limit|429|503/i.test(message);
}

function sleep(ms, signal) {
  return new Promise((resolve) => {
    if (signal && signal.aborted) return resolve();
    const done = () => {
      clearTimeout(timer);
      if (signal) signal.removeEventListener("abort", done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    if (signal) signal.addEventListener("abort", done, { once: true });
  });
}

async function runAttempt(name, original, args, toolCtx, timeoutMs) {
  if (!(timeoutMs > 0)) return await original(args, toolCtx);
  const parent = toolCtx && (toolCtx.abort || toolCtx.signal);
  if (parent && parent.aborted) {
    const err = new Error("tool aborted");
    err.name = "AbortError";
    throw err;
  }
  const controller = new AbortController();
  let timer = null;
  let rejectAbort;
  const abortPromise = new Promise((_, reject) => {
    rejectAbort = reject;
  });
  const onParentAbort = () => {
    try {
      controller.abort();
    } catch {}
    const err = new Error("tool aborted");
    err.name = "AbortError";
    rejectAbort(err);
  };
  if (parent) parent.addEventListener("abort", onParentAbort, { once: true });
  const childCtx = toolCtx
    ? { ...toolCtx, abort: controller.signal, signal: controller.signal }
    : toolCtx;
  const timeoutPromise = new Promise((_, reject) => {
    timer = setTimeout(() => {
      const err = new ToolTimeoutError(name, timeoutMs);
      reject(err);
      try {
        controller.abort(err);
      } catch {}
    }, timeoutMs);
  });
  try {
    const promise = Promise.resolve().then(() => original(args, childCtx));
    promise.catch(() => {});
    return await Promise.race([promise, timeoutPromise, abortPromise]);
  } finally {
    if (timer) clearTimeout(timer);
    if (parent) parent.removeEventListener("abort", onParentAbort);
  }
}

async function runGuarded(name, original, args, toolCtx, timeoutMs, retries) {
  const safe = isRetryableTool(name);
  const maxRetries = safe ? Math.max(0, retries) : 0;
  let lastErr;
  for (let attempt = 0; attempt <= maxRetries; attempt++) {
    try {
      return await runAttempt(name, original, args, toolCtx, timeoutMs);
    } catch (err) {
      lastErr = err;
      const parent = toolCtx && (toolCtx.abort || toolCtx.signal);
      if (attempt >= maxRetries || (parent && parent.aborted) || !shouldRetryError(err)) break;
      await sleep(200 * (attempt + 1), parent);
      if (parent && parent.aborted) break;
    }
  }
  throw lastErr;
}

export default {
  id: "warden.tool-guard",
  setup: async (ctx) => {
    const timeoutMs = envNumber("WARDEN_TOOL_TIMEOUT_MS");
    const retries = envNumber("WARDEN_TOOL_RETRIES");
    if (timeoutMs <= 0 && retries <= 0) return;
    await ctx.tool.transform((tools) => {
      const defs = typeof tools.list === "function" ? tools.list() : [];
      for (const def of defs) {
        const name = def && def.name;
        if (!name) continue;
        const lower = String(name).toLowerCase();
        if (lower === "question" || lower === "confirm") continue;
        if (def.execute && def.execute.__wardenToolGuard) continue;
        tools.update(name, (tool) => {
          const original = tool.execute;
          if (typeof original !== "function" || original.__wardenToolGuard) return;
          const wrapped = async (args, toolCtx) => {
            return await runGuarded(name, original, args, toolCtx, timeoutMs, retries);
          };
          wrapped.__wardenToolGuard = true;
          tool.execute = wrapped;
        });
      }
    });
  },
};
