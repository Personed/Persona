import { useEffect, useState } from "react";
import { client } from "../../client.ts";
import { useI18n } from "../i18n/context.tsx";
import { userError } from "../user-error.ts";

function localizedComputerName(name: string, t: (value: string) => string) {
  return name === "服务所在电脑" || name === "服务所在容器" ? t(name) : name;
}

export function useConnectionContext(botId?: number) {
  const { t } = useI18n();
  const [target, setTarget] = useState<{
    id: number;
    name: string;
    computer: string;
  }>();
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    void Promise.all([client.bots.list(), client.computer.list()]).then(
      ([bots, computers]) => {
        if (!current) return;
        const bot =
          botId === undefined
            ? bots[0]
            : bots.find((item) => item.id === botId);
        if (!bot) {
          setError("Crie um Bot primeiro.");
          return;
        }
        const binding = computers.bindings[String(bot.id)];
        const computerName = computers.items.find(
          (item) => item.id === binding?.computerId,
        )?.name;
        setTarget({
          id: bot.id,
          name: bot.name,
          computer: localizedComputerName(
            computerName ?? "Nenhum computador atribuído",
            t,
          ),
        });
      },
      (cause) => {
        if (current)
          setError(userError(cause, "Falha ao ler informações de conexão."));
      },
    );
    return () => {
      current = false;
    };
  }, [botId, t]);
  return { target, error };
}
