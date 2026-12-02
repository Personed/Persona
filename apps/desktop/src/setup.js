const bridge = window.personaSetup;
const form = document.querySelector("#setup");
const choices = document.querySelector("#choices");
const remote = document.querySelector("#remote");
const localOptions = document.querySelector("#local");
const address = document.querySelector("#url");
const name = document.querySelector("#name");
const saved = document.querySelector("#saved");
const progress = document.querySelector("#progress");
const phase = document.querySelector("#phase");
const error = document.querySelector("#error");
const kiri = document.querySelector("#kiri");
const cancel = document.querySelector("#cancel");
const next = document.querySelector("#continue");
let connections = [];
let stage;
document.documentElement.dataset.platform = bridge.platform;
if (bridge.platform === "darwin") {
  document.querySelector("#kiri-description").textContent =
    "Usa o motor isolado incluído no Persona. Na primeira abertura, o Persona prepara as imagens necessárias.";
}

function setNext(label, pending = false) {
  next.textContent = label;
  next.setAttribute("aria-busy", String(pending));
  if (pending) {
    const spinner = document.createElement("span");
    spinner.className = "button-spinner";
    spinner.setAttribute("aria-hidden", "true");
    next.prepend(spinner);
  }
}

function updateMode() {
  const local = new FormData(form).get("mode") === "local";
  remote.hidden = local;
  localOptions.hidden = !local;
  address.required = !local;
  name.required = !local;
  error.hidden = true;
  kiri.hidden = true;
  setNext("Continuar");
}
const errorTranslations = {
  "首次准备可能需要几分钟…": "A preparação inicial pode levar alguns minutos…",
  "正在启动 Persona…": "Iniciando Persona…",
  "Verificando o Kiri e as permissões…": "Verificando o Kiri e as permissões…",
  "Persona 已启动。": "Persona iniciado.",
  "无法执行安装命令。请检查运行环境和权限。":
    "Não foi possível executar o comando de instalação. Verifique o ambiente e as permissões.",
  "安装步骤未完成。请检查网络和运行环境后重试。":
    "Etapa de instalação não concluída. Verifique a rede e o ambiente e tente novamente.",
};

form.addEventListener("change", updateMode);
bridge.progress((value) => {
  stage = value.phase;
  phase.textContent = errorTranslations[value.message] || value.message;
});
cancel.addEventListener("click", () => bridge.cancel());
kiri.addEventListener("click", async () => {
  try {
    await bridge.kiri();
  } catch (cause) {
    error.textContent =
      (typeof cause === "string" ? cause : cause?.message) ||
      "Não foi possível abrir as instruções do Kiri.";
    error.hidden = false;
    error.focus();
  }
});
form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (next.disabled) return;
  const data = new FormData(form);
  const local = data.get("mode") === "local";
  choices.disabled = true;
  form.setAttribute("aria-busy", "true");
  setNext(local ? "Iniciando…" : "Conectando…", true);
  next.disabled = true;
  remote.inert = true;
  localOptions.disabled = true;
  progress.hidden = false;
  cancel.hidden = false;
  error.hidden = true;
  kiri.hidden = true;
  stage = undefined;
  phase.textContent = local
    ? "Preparando serviço local…"
    : "Verificando servidor…";
  try {
    const result = await bridge.submit(
      local
        ? { mode: "local", runtime: data.get("runtime") }
        : { mode: "existing", url: address.value, name: name.value },
    );
    if (result.cancelled) {
      error.textContent = "Operação cancelada. Você pode tentar novamente.";
      error.hidden = false;
      return;
    }
    if (!result.ok) throw new Error(result.error);
  } catch (cause) {
    const message = errorTranslations[cause.message] || cause.message;
    error.textContent = message;
    error.hidden = false;
    kiri.hidden =
      document.documentElement.dataset.platform === "darwin" ||
      !local ||
      stage !== "checking";
    error.focus();
  } finally {
    choices.disabled = false;
    form.setAttribute("aria-busy", "false");
    setNext(error.hidden ? "Continuar" : "Tentar novamente");
    next.disabled = false;
    remote.inert = false;
    localOptions.disabled = false;
    progress.hidden = true;
    cancel.hidden = true;
  }
});
bridge.state().then((state) => {
  connections = state.instances.filter((item) => item.mode === "existing");
  for (const connection of connections) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "button";
    button.dataset.variant = "secondary";
    button.textContent = connection.name;
    button.addEventListener("click", () => {
      address.value = connection.url;
      name.value = connection.name;
      address.focus();
    });
    saved.append(button);
  }
  document.querySelector("#saved-label").hidden = !connections.length;
  if (state.selected?.mode === "local") {
    const selectedRuntime =
      state.selected.runtime === "docker"
        ? "kiri"
        : (state.selected.runtime ?? "native");
    form.querySelector(`[name="runtime"][value="${selectedRuntime}"]`).checked =
      true;
  }
  if (!state.prepare && state.selected?.mode === "existing") {
    form.querySelector('[value="existing"]').checked = true;
    address.value = state.selected.url;
    name.value = state.selected.name;
    updateMode();
  }
  if (state.error) {
    error.textContent = state.error;
    error.hidden = false;
  }
  if (state.prepare) form.requestSubmit();
});
