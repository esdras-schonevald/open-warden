// Warden interactive tools plugin. Loaded only for TUI sessions.
//
// The tools ask the engine's form service for a single interactive prompt and
// wait for the TUI to answer or cancel it.

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function unwrapData(value) {
  if (value && typeof value === "object" && "data" in value) return value.data;
  return value;
}

async function ask(ctx, toolCtx, title, metadata, fields) {
  const sessionID = toolCtx.sessionID;
  const created = unwrapData(await ctx.session.form.create({
    sessionID,
    title,
    metadata,
    fields,
  }));
  if (!created || !created.id) {
    throw new Error("Interactive prompt could not be created");
  }
  const signal = toolCtx.signal;
  for (;;) {
    if (signal && signal.aborted) {
      try {
        await ctx.session.form.cancel({ sessionID, formID: created.id, message: "cancelled" });
      } catch {}
      throw new Error("The user dismissed this prompt");
    }
    const detail = unwrapData(await ctx.session.form.get({ sessionID, formID: created.id }));
    const state = detail && detail.state ? detail.state : undefined;
    if (state && state.status === "answered") {
      return state.answer || {};
    }
    if (state && state.status === "cancelled") {
      throw new Error(state.message || "The user dismissed this prompt");
    }
    await sleep(100);
  }
}

function answerText(value) {
  if (Array.isArray(value)) return value.join(", ");
  if (value === undefined || value === null) return "";
  return String(value);
}

export default {
  id: "warden.interactive",
  setup: async (ctx) => {
    await ctx.tool.transform((tools) => {
      tools.remove("question");

      tools.add({
        name: "question",
        options: { codemode: false },
        description: [
          "Ask the user a single question during execution.",
          "Provide 2-3 options. By default the UI also offers a free-text answer; set only_options to true (--only-options) to allow only the provided options.",
          "Ask only one question per tool call.",
        ].join(" "),
        input: {
          type: "object",
          properties: {
            header: {
              type: "string",
              description: "Very short label for the question (max 30 chars)",
            },
            question: {
              type: "string",
              description: "Complete question text",
            },
            options: {
              type: "array",
              minItems: 2,
              maxItems: 3,
              description: "The 2-3 options the user can choose from",
              items: {
                type: "object",
                properties: {
                  label: { type: "string", description: "Option text" },
                  description: { type: "string", description: "Short explanation of the option" },
                },
                required: ["label"],
                additionalProperties: false,
              },
            },
            only_options: {
              type: "boolean",
              description: "When true (--only-options), do not allow a free-text answer",
            },
          },
          required: ["question", "options"],
          additionalProperties: false,
        },
        output: {
          type: "object",
          properties: {
            answer: { type: "string" },
          },
          required: ["answer"],
          additionalProperties: false,
        },
        execute: async (args, toolCtx) => {
          const question = String(args.question || "").trim();
          if (!question) throw new Error("question must not be empty");
          const options = Array.isArray(args.options) ? args.options : [];
          if (options.length < 2 || options.length > 3) {
            throw new Error("question requires 2-3 options");
          }
          const onlyOptions = Boolean(
            args.only_options ?? args["--only-options"] ?? args.onlyOptions ?? false
          );
          const fields = [{
            key: "q0",
            title: String(args.header || "Question"),
            description: question,
            type: "string",
            required: true,
            options: options.map((option) => ({
              value: String(option.label),
              label: String(option.label),
              ...(option.description ? { description: String(option.description) } : {}),
            })),
            custom: !onlyOptions,
          }];
          const answer = await ask(ctx, toolCtx, "Question", { kind: "question" }, fields);
          const text = answerText(answer.q0);
          return {
            output: { answer: text },
            content: "User answered: " + text,
            metadata: { answer: text },
          };
        },
      });

      tools.add({
        name: "confirm",
        options: { codemode: false },
        description:
          "Ask the user to confirm something before starting implementation. The TUI shows a clickable confirmation button and returns whether the user confirmed.",
        input: {
          type: "object",
          properties: {
            message: {
              type: "string",
              description: "What the user is confirming",
            },
          },
          required: ["message"],
          additionalProperties: false,
        },
        output: {
          type: "object",
          properties: {
            confirmed: { type: "boolean" },
          },
          required: ["confirmed"],
          additionalProperties: false,
        },
        execute: async (args, toolCtx) => {
          const message = String(args.message || args.question || "").trim();
          if (!message) throw new Error("message must not be empty");
          const fields = [{
            key: "confirm",
            title: "Confirm",
            description: message,
            type: "string",
            required: true,
            options: [{ value: "confirm", label: "Confirm" }],
            custom: false,
          }];
          await ask(ctx, toolCtx, "Confirmation", { kind: "confirm" }, fields);
          return {
            output: { confirmed: true },
            content: "User confirmed.",
            metadata: { confirmed: true },
          };
        },
      });

      tools.add({
        name: "review_changes",
        options: { codemode: false },
        description: [
          "Open Warden's local post-implementation review screen in TUI sessions.",
          "Shows the diagram of new OO classes/relationships, a compact diff of modified code files, an optional short comment, and one Commit button.",
          "commit_message is required; the review commits only current-implementation files/hunks in rounds of at most five code files, then returns continuation permission after the final round commits.",
          "Unavailable outside interactive TUI sessions.",
        ].join(" "),
        input: {
          type: "object",
          properties: {
            commit_message: {
              description: "Required commit message string (1..500 characters after trimming). Multi-round commits get a round suffix.",
            },
            comment: {
              description: "Optional short comment string shown on the review screen (max 1000 characters).",
            },
            diagram: {
              description: "Optional agent-generated fallback diagram object (languages, classes, relationships).",
            },
          },
          additionalProperties: true,
        },
        output: {
          type: "object",
          properties: {
            status: { type: "string" },
            continue: { type: "boolean" },
            code: { type: "string" },
            message: { type: "string" },
            commits: { type: "array" },
            details: { type: "object" },
          },
          additionalProperties: true,
        },
        execute: async (args, toolCtx) => {
          const sessionID = toolCtx.sessionID;
          const created = unwrapData(await ctx.session.form.create({
            sessionID,
            title: "Review changes",
            metadata: { kind: "review_changes", input: args || {} },
            fields: [{
              key: "review",
              title: "Review",
              description: "",
              type: "string",
              required: false,
              custom: false,
            }],
          }));
          if (!created || !created.id) {
            throw new Error("Review screen could not be created");
          }
          const signal = toolCtx.signal;
          const cancelledResult = () => ({
            status: "error",
            continue: false,
            code: "review_cancelled",
            message: "Review cancelled by user or session interrupt.",
          });
          let result;
          for (;;) {
            let detail;
            try {
              detail = unwrapData(await ctx.session.form.get({ sessionID, formID: created.id }));
            } catch (err) {
              if (signal && signal.aborted) {
                try {
                  await ctx.session.form.cancel({ sessionID, formID: created.id, message: "cancelled" });
                } catch {}
                result = cancelledResult();
                break;
              }
              throw err;
            }
            const state = detail && detail.state ? detail.state : undefined;
            if (state && state.status === "answered") {
              const raw = answerText(state.answer ? state.answer.review : "");
              try {
                result = JSON.parse(raw);
              } catch {
                throw new Error("Review screen returned an invalid result");
              }
              break;
            }
            if (state && state.status === "cancelled") {
              const msg = state.message || "";
              try {
                result = JSON.parse(msg);
              } catch {
                result = {
                  status: "error",
                  continue: false,
                  code: "review_cancelled",
                  message: msg || "Review cancelled by user or session interrupt.",
                };
              }
              break;
            }
            if (signal && signal.aborted) {
              try {
                await ctx.session.form.cancel({ sessionID, formID: created.id, message: "cancelled" });
              } catch {}
              result = cancelledResult();
              break;
            }
            await sleep(100);
          }
          return {
            output: result,
            content: JSON.stringify(result),
            metadata: result,
          };
        },
      });
    });
  },
};
