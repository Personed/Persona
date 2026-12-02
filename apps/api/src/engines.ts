import { BACKGROUND_CONTEXT as context } from "@earendil-works/chord/context";
import { ORPCError, os } from "@orpc/server";
import type { Bots } from "@persona/agent/bots";
import { engineCatalog, type Runtime } from "@persona/agent/runtime";
import { WorkError } from "@persona/agent/work";
import { z } from "zod";
import { botConversation, botTarget } from "./conversation.ts";

const providerIDs = engineCatalog().map(({ id }) => id);
const noNul = z
  .custom<string>(
    (value) => typeof value === "string" && !value.includes("\0"),
    {
      abort: false,
    },
  )
  .meta({ apiContract: { not: { pattern: "\\u0000" } } });

const config = z
  .object({
    provider: z
      .string()
      .min(1)
      .max(128)
      .check(
        z
          .custom<string>(
            (id) => typeof id === "string" && providerIDs.includes(id),
            { abort: false },
          )
          .meta({ apiContract: { enum: providerIDs } }),
      ),
    model: z.string().min(1).max(256).nullable(),
    command: z.string().min(1).max(4096).check(noNul).optional(),
    args: z.array(z.string().max(4096).check(noNul)).max(64).optional(),
    options: z
      .record(z.string().min(1).max(128), z.string().max(1024))
      .optional(),
  })
  .strict();

export function engineRouter(bots: Bots, runtime?: Runtime) {
  async function target(botId: number) {
    await botConversation(bots, botId);
    if (!runtime) throw new ORPCError("NOT_IMPLEMENTED");
    return runtime;
  }
  async function inspect(
    runtime: Runtime,
    botId: number,
    selected: Parameters<Runtime["connections"]["inspect"]>[1],
    refresh?: boolean,
  ) {
    try {
      return await runtime.connections.inspect(
        botId,
        selected,
        context,
        refresh,
      );
    } catch (error) {
      if (error instanceof WorkError)
        throw new ORPCError(error.code, { message: error.message });
      throw error;
    }
  }
  return {
    catalog: os.handler(() => engineCatalog()),
    available: os.input(botTarget).handler(async ({ input }) => {
      const runtime = await target(input.botId);
      return inspect(
        runtime,
        input.botId,
        (await runtime.profile(input.botId, context)).config,
      );
    }),
    select: os
      .input(
        botTarget.extend({
          model: config.shape.model,
          options: config.shape.options,
          revision: z.number().int().nonnegative(),
          requestId: z.uuid(),
        }),
      )
      .handler(async ({ input }) => {
        try {
          const runtime = await target(input.botId);
          return await runtime.select(input.botId, input, context);
        } catch (error) {
          if (error instanceof WorkError)
            throw new ORPCError(error.code, { message: error.message });
          throw error;
        }
      }),
    configure: os
      .input(
        botTarget.extend({
          config,
          revision: z.number().int().nonnegative(),
          requestId: z.uuid(),
        }),
      )
      .handler(async ({ input }) => {
        try {
          return await (await target(input.botId)).configure(
            input.botId,
            input,
            context,
          );
        } catch (error) {
          if (error instanceof WorkError)
            throw new ORPCError(error.code, { message: error.message });
          throw error;
        }
      }),
    models: os.input(botTarget).handler(async ({ input }) => {
      const runtime = await target(input.botId);
      return runtime.connections.catalog(
        input.botId,
        context,
        (await runtime.profile(input.botId, context)).config,
      );
    }),
    inspect: os
      .input(
        botTarget.extend({
          config: config.optional(),
          provider: config.shape.provider.optional(),
          refresh: z.boolean().optional(),
        }),
      )
      .handler(async ({ input }) => {
        const runtime = await target(input.botId);
        const selected =
          input.config ?? (await runtime.profile(input.botId, context)).config;
        return inspect(
          runtime,
          input.botId,
          input.provider ? { ...selected, provider: input.provider } : selected,
          input.refresh,
        );
      }),
    install: os
      .input(botTarget.extend({ config }))
      .handler(async ({ input }) => {
        const runtime = await target(input.botId);
        if ((await runtime.profile(input.botId, context)).busy)
          throw new ORPCError("CONFLICT");
        const config = await runtime.connections.install(
          input.botId,
          input.config,
          context,
        );
        return {
          config,
          connection: await runtime.connections.inspect(
            input.botId,
            config,
            context,
            true,
          ),
        };
      }),
    login: os
      .input(
        botTarget.extend({
          config,
          providerId: z.string().max(256).optional(),
          method: z.number().int().nonnegative().optional(),
          inputs: z
            .record(z.string().max(256), z.string().max(4096))
            .optional(),
        }),
      )
      .handler(async ({ input }) =>
        (await target(input.botId)).connections.login(
          input.botId,
          input.config,
          context,
          input,
        ),
      ),
    loginState: os
      .input(botTarget)
      .handler(async ({ input }) =>
        (await target(input.botId)).connections.loginState(input.botId),
      ),
    cancelLogin: os
      .input(botTarget)
      .handler(async ({ input }) =>
        (await target(input.botId)).connections.cancelLogin(input.botId),
      ),
    answerLogin: os
      .input(botTarget.extend({ code: z.string().min(1).max(4096) }))
      .handler(async ({ input }) =>
        (await target(input.botId)).connections.answerLogin(
          input.botId,
          input.code,
        ),
      ),
    controls: os
      .input(botTarget)
      .handler(async ({ input }) =>
        (await target(input.botId)).controls(input.botId, context),
      ),
    get: os
      .input(botTarget)
      .handler(async ({ input }) =>
        (await target(input.botId)).profile(input.botId, context),
      ),
    compact: os
      .input(botTarget.extend({ requestId: z.uuid() }))
      .handler(async ({ input }) => {
        try {
          return {
            id: await (await target(input.botId)).compact(
              input.botId,
              input.requestId,
              context,
            ),
          };
        } catch (error) {
          if (error instanceof WorkError)
            throw new ORPCError(error.code, { message: error.message });
          throw error;
        }
      }),
    usage: os
      .input(
        z.object({
          botId: z.number().int().nonnegative().optional(),
          harness: z.string().min(1).max(128).optional(),
          provider: z.string().max(256).optional(),
          model: z.string().max(256).optional(),
          from: z.number().nonnegative().optional(),
          to: z.number().nonnegative().optional(),
        }),
      )
      .handler(async ({ input }) =>
        runtime
          ? runtime.usage(
              (await bots.list(context)).map((bot) => bot.id),
              input,
              context,
            )
          : [],
      ),
    takeRequest: os
      .input(botTarget.extend({ id: z.uuid(), view: z.uuid() }))
      .handler(async ({ input }) =>
        (await target(input.botId)).takeRequest(
          input.botId,
          input.id,
          input.view,
          context,
        ),
      ),
    answer: os
      .input(
        botTarget.extend({
          id: z.string().min(1).max(256),
          allow: z.boolean(),
          text: z.string().max(16000).optional(),
          answers: z
            .record(
              z.string().max(256),
              z.array(z.string().max(16000)).max(100),
            )
            .optional(),
          optionId: z.string().max(256).optional(),
        }),
      )
      .handler(async ({ input }) => {
        await (await target(input.botId)).answer(
          input.botId,
          input.id,
          input,
          context,
        );
        return { ok: true };
      }),
  };
}
