# Persona desktop — Tauri 3

Este é o app desktop principal. Não usa Electron.

## Executar e gerar instalador

Na raiz do repositório:

```sh
pnpm desktop
pnpm --filter @persona/desktop dist
```

Requer Node >=24, pnpm, Rust >=1.95, MSVC e WebView2 no Windows.
O instalador NSIS é gerado em
`apps/desktop/src-tauri/target/release/bundle/nsis/*-setup.exe`.
Ele inclui Node, o serviço e a interface. Instala somente para o usuário atual
e oferece instalação do WebView2 quando necessário.

## Dados e contas

O shell Rust baixa o MSI oficial do Kiri para a arquitetura do Windows, confere o SHA-256 fixado no código e instala para o usuário atual. Depois inicia o Kiri. O instalador beta atual do Kiri não tem assinatura de código, então o Windows pode pedir confirmação. Na primeira vez, a configuração do WSL2 pode pedir aprovação do Windows, a escolha de uma distribuição Linux e uma reinicialização. Atualizações do Kiri precisam revisar a versão e os resumos oficiais em `src/kiri.rs`.

Ao criar um Bot local, o Persona prepara automaticamente um contêiner Kiri exclusivo e seu volume persistente. A imagem contém X11, um gerenciador de janelas leve e Chromium. O Kiri usa WSL2 no Windows; o contêiner do Bot não é uma VM separada.

O app instalado mantém os dados em `%LOCALAPPDATA%/app.persona.desktop`.
O serviço nativo persiste Bots e histórico entre execuções. Ele usa as contas,
instalações e permissões do usuário do sistema operacional. O modo Kiri usa
seu próprio perfil e volumes. O menu permite alternar ambientes e abrir a
confirmação nativa para backup ou restauração.

O Persona mantém perfis Docker existentes no engine original, inclusive em
backups e restaurações pelo mesmo perfil. Para migrar, pare os Bots, exporte e
verifique os volumes no Docker e restaure os arquivos em um perfil Kiri
separado. Os dois engines armazenam volumes com o mesmo nome separadamente.
Para importar um backup cifrado para um perfil vazio:

```powershell
persona.exe --import-backup C:\caminho\backup.persona
```

A senha é lida sem eco; ela não entra em argumentos ou logs. A restauração cria
um perfil novo e mantém a origem intacta. Os nomes internos `pilot-local-*` e
`pilot-docker-*` permanecem compatíveis com os arquivos do piloto anterior.

## Fronteiras e verificação

Rust controla o supervisor Node por pipes privados. Tokens de sessão não chegam
ao JavaScript da WebView. A origem HTTP é validada, o cookie é HttpOnly e cada
comando IPC verifica a janela e a origem. Setup, manutenção e preparação têm
capabilities separadas. O processo nativo termina somente seus descendentes.

Os smokes existentes usam homes e dados sintéticos. O build do instalador roda
o smoke de ciclo de vida com um `LOCALAPPDATA` temporário; ele não instala o
produto nem acessa perfis reais. Os testes de serviço, backup e persistência
ficam neste diretório. O teste de input usa uma janela Chromium dedicada, não
o navegador pessoal.

Tauri está fixado em `3.0.0-alpha.6`. O suporte de build do instalador é Windows.
Linux/macOS e migração de um perfil real exigem aceitação própria. Kiri real
deve ser testado em um ambiente isolado autorizado. A comunicação HTTP loopback
não promete proteção contra outro processo local hostil.

## Prévia para macOS 15 Sequoia

O workflow `macOS desktop preview` gera DMGs separados para Apple silicon
(`arm64`) e Intel (`x86_64`). Ele verifica os recursos da aplicação, a
arquitetura, a assinatura ad hoc, um primeiro início local sem isolamento
em um usuário descartável e a integridade da imagem. A prévia não é notarizada.

Instale e abra o [Kiri oficial](https://runkiri.com/download/) antes de
selecionar o ambiente isolado no Persona. O Persona usa o socket dedicado do
Kiri, sem depender de mudar o contexto padrão do Docker ou de vincular
`/var/run/docker.sock` no Mac. O Kiri usa uma VM Linux compartilhada nessa
plataforma. O modo isolado real e o ciclo de vida no Kiri precisam passar em
um Mac com virtualização disponível; o smoke do DMG não prova isso.
A manutenção gráfica com backup/restauração e o controle nativo com
permissões do macOS não fazem parte da aceitação desta prévia.
