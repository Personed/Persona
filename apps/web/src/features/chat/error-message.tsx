import { MessageBubble } from "@persona/ui/message";
import { WarningIcon } from "@phosphor-icons/react/dist/csr/Warning";
import { useI18n } from "../i18n/context.tsx";
import type { Language } from "../i18n/types.ts";

export function displayFailure(error: string, language: Language): string {
  if (language === "zh-CN") return error;
  const reference = error.match(/〔[^〕]+〕\s*$/)?.[0] ?? "";
  const suffix = reference ? ` ${reference}` : "";
  const rateLimited =
    error.startsWith("模型服务限流") ||
    /"(?:status|code)"\s*:\s*429/.test(error) ||
    /rate limit|free-models-per-day/i.test(error);
  if (rateLimited)
    return `O provedor do modelo atingiu o limite de requisições. Aguarde a renovação da quota ou configure créditos/outro provedor.${suffix}`;
  if (error.startsWith("模型账号认证失败"))
    return `A autenticação da conta do modelo falhou. Verifique a credencial do provedor.${suffix}`;
  if (error.startsWith("模型服务拒绝访问"))
    return `O provedor do modelo recusou o acesso. Verifique permissões, saldo ou região.${suffix}`;
  if (error.startsWith("模型服务暂时不可用"))
    return `O serviço do modelo está temporariamente indisponível. Tente novamente em instantes.${suffix}`;
  if (error.startsWith("连接失败，原因待确认"))
    return `Falha de conexão com o modelo. Verifique a rede e tente novamente.${suffix}`;
  if (error.startsWith("回复失败，原因待确认"))
    return `A resposta falhou. Verifique a configuração do modelo e tente novamente.${suffix}`;
  if (error.length > 500 && /^[{[]/.test(error.trim()))
    return `A resposta falhou. Verifique a configuração, quota e conexão do modelo.${suffix}`;
  return error;
}

export function ErrorMessage({ children }: { children: string }) {
  const { language } = useI18n();
  return (
    <article className="message assistant message-error">
      <MessageBubble side="incoming">
        <div className="message-error-content" role="alert">
          <WarningIcon aria-hidden="true" />
          <p>{displayFailure(children, language)}</p>
        </div>
      </MessageBubble>
    </article>
  );
}
