use sha2::{Digest, Sha256};
use std::{
    env, fs,
    os::windows::process::CommandExt,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    thread,
    time::{Duration, Instant},
};

const INSTALL_TIMEOUT: Duration = Duration::from_secs(30 * 60);
const READY_TIMEOUT: Duration = Duration::from_secs(10);
const CREATE_NO_WINDOW: u32 = 0x08000000;

struct Release {
    url: &'static str,
    sha256: &'static str,
}
fn release() -> Result<Release, String> {
    match env::consts::ARCH {
        "x86_64" => Ok(Release {
            url: "https://github.com/libracoder/kiri/releases/download/v0.3.0/Kiri-0.3.0-x86_64.msi",
            sha256: "54a4908b9d8818cf6d5c6d9d4e4574513bf67e04463794c4587c68d6a83c5de7",
        }),
        "aarch64" => Ok(Release {
            url: "https://github.com/libracoder/kiri/releases/download/v0.3.0/Kiri-0.3.0-arm64.msi",
            sha256: "ea0429774511c8076e73836203a08db44ea03c6a850482b2e54298b4aa4b0451",
        }),
        _ => Err(
            "O Persona precisa do Kiri para criar os contêineres isolados. Este processador ainda não é compatível."
                .into(),
        ),
    }
}

fn install_paths() -> Result<(PathBuf, PathBuf), String> {
    let root = env::var_os("LOCALAPPDATA")
        .map(PathBuf::from)
        .ok_or("O Windows não informou a pasta local do usuário.")?
        .join("Kiri");
    Ok((root.join("bin").join("kiri.exe"), root.join("kiri-win.exe")))
}

fn system_executable(name: &str) -> Result<PathBuf, String> {
    let path = env::var_os("SystemRoot")
        .map(PathBuf::from)
        .ok_or("O Windows não informou a pasta do sistema.")?
        .join("System32")
        .join(name);
    if !path.is_file() {
        return Err(format!(
            "O executável do Windows não foi encontrado: {name}."
        ));
    }
    Ok(path)
}

fn find_cli(expected: &Path) -> Option<PathBuf> {
    if expected.is_file() {
        return Some(expected.to_path_buf());
    }
    env::var_os("PATH")?
        .to_string_lossy()
        .split(';')
        .map(|directory| PathBuf::from(directory).join("kiri.exe"))
        .find(|path| path.is_file())
}

fn is_ready(cli: &Path) -> bool {
    let Ok(mut child) = Command::new(cli)
        .args(["info", "--format", "{{.OSType}}"])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW)
        .spawn()
    else {
        return false;
    };
    let deadline = Instant::now() + READY_TIMEOUT;
    loop {
        match child.try_wait() {
            Ok(Some(_)) => {
                return child.wait_with_output().is_ok_and(|output| {
                    output.status.success()
                        && String::from_utf8_lossy(&output.stdout).trim() == "linux"
                });
            }
            Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(100)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return false;
            }
        }
    }
}

fn download_installer(
    path: &Path,
    release: &Release,
    cancelled: &impl Fn() -> bool,
) -> Result<(), String> {
    let curl = system_executable("curl.exe")?;
    let mut child = Command::new(curl)
        .args([
            "--fail",
            "--location",
            "--silent",
            "--show-error",
            "--proto",
            "=https",
            "--proto-redir",
            "=https",
            "--max-time",
            "900",
            "--output",
        ])
        .arg(path)
        .arg(release.url)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW)
        .spawn()
        .map_err(|_| "Não foi possível iniciar o download verificado do Kiri.".to_string())?;
    let deadline = Instant::now() + Duration::from_secs(15 * 60);
    loop {
        if cancelled() {
            let _ = child.kill();
            let _ = child.wait();
            return Err("Download do Kiri cancelado.".into());
        }
        match child.try_wait() {
            Ok(Some(status)) if status.success() => break,
            Ok(Some(_)) => {
                return Err("Não foi possível baixar o instalador oficial do Kiri.".into());
            }
            Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(200)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return Err("O download do Kiri excedeu o tempo limite.".into());
            }
        }
    }
    let size = fs::metadata(path)
        .map_err(|_| "O download do Kiri foi interrompido.".to_string())?
        .len();
    if size > 100 * 1024 * 1024 {
        return Err("O instalador do Kiri excede o tamanho esperado.".into());
    }
    let bytes = fs::read(path).map_err(|_| "O download do Kiri foi interrompido.".to_string())?;
    let digest = format!("{:x}", Sha256::digest(&bytes));
    if digest != release.sha256 {
        return Err("A verificação de integridade do instalador do Kiri falhou.".into());
    }
    Ok(())
}

fn install(
    cli: &Path,
    cancelled: &impl Fn() -> bool,
    progress: &impl Fn(&str, &str),
) -> Result<(), String> {
    let release = release()?;
    let installer = env::temp_dir().join(format!("persona-kiri-{}.msi", uuid::Uuid::new_v4()));
    progress("runtime", "Baixando e verificando o runtime Kiri…");
    let result = (|| {
        download_installer(&installer, &release, cancelled)?;
        if cancelled() {
            return Err("Instalação do Kiri cancelada.".into());
        }
        progress("runtime", "Instalando o runtime Kiri para este usuário…");
        let msiexec = system_executable("msiexec.exe")?;
        let status = Command::new(msiexec)
            .args(["/i"])
            .arg(&installer)
            .args(["/qn", "/norestart"])
            .creation_flags(CREATE_NO_WINDOW)
            .status()
            .map_err(|_| "Não foi possível iniciar a instalação do Kiri.".to_string())?;
        if !status.success() && status.code() != Some(3010) {
            return Err(format!(
                "A instalação do Kiri terminou com o código {}.",
                status.code().unwrap_or(-1)
            ));
        }
        if !cli.is_file() {
            return Err(
                "A instalação do Kiri terminou, mas o comando kiri.exe não foi encontrado.".into(),
            );
        }
        Ok(())
    })();
    let _ = fs::remove_file(installer);
    result
}

pub fn ensure_ready(
    progress: impl Fn(&str, &str),
    cancelled: impl Fn() -> bool,
) -> Result<(), String> {
    let (expected_cli, gui) = install_paths()?;
    let mut cli = find_cli(&expected_cli);
    if cli.is_none() {
        install(&expected_cli, &cancelled, &progress)?;
        cli = find_cli(&expected_cli);
    }
    let cli = cli.ok_or("O Kiri não foi localizado após a instalação.")?;
    if is_ready(&cli) {
        return Ok(());
    }
    if cancelled() {
        return Err("Preparação do Kiri cancelada.".into());
    }
    progress(
        "runtime",
        "Abrindo o Kiri para concluir a preparação do Linux. O Windows pode pedir autorização do WSL2 e uma reinicialização.",
    );
    if gui.is_file() {
        Command::new(&gui)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|_| "Não foi possível abrir a configuração do Kiri.".to_string())?;
    } else {
        return Err(
            "O Kiri foi instalado, mas a interface de configuração não foi encontrada.".into(),
        );
    }
    let deadline = Instant::now() + INSTALL_TIMEOUT;
    while Instant::now() < deadline {
        if cancelled() {
            return Err("Preparação do Kiri cancelada.".into());
        }
        if is_ready(&cli) {
            progress(
                "runtime",
                "Kiri está pronto. Preparando o ambiente do agente…",
            );
            return Ok(());
        }
        thread::sleep(Duration::from_secs(2));
    }
    Err(
        "O Kiri ainda não está pronto. Termine a configuração do Linux na janela do Kiri e tente novamente."
            .into(),
    )
}
