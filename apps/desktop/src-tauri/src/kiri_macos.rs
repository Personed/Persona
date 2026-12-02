use std::{
    env, fs,
    os::unix::fs::FileTypeExt,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    thread,
    time::{Duration, Instant},
};

fn ready(cli: &Path, socket: &Path, cancelled: &impl Fn() -> bool) -> bool {
    if !fs::symlink_metadata(socket).is_ok_and(|entry| entry.file_type().is_socket()) {
        return false;
    }
    let Ok(mut child) = Command::new(cli)
        .args(["info", "--format", "{{.OSType}}"])
        .env_remove("DOCKER_HOST")
        .env_remove("DOCKER_CONTEXT")
        .env_remove("KIRI_SOCKET")
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
    else {
        return false;
    };
    let deadline = Instant::now() + Duration::from_secs(5);
    while !cancelled() && Instant::now() < deadline {
        match child.try_wait() {
            Ok(Some(status)) => {
                return status.success()
                    && child
                        .wait_with_output()
                        .is_ok_and(|output| output.stdout.trim_ascii() == b"linux");
            }
            Ok(None) => thread::sleep(Duration::from_millis(100)),
            Err(_) => break,
        }
    }
    let _ = child.kill();
    let _ = child.wait();
    false
}

pub fn ensure_ready(
    progress: impl Fn(&str, &str),
    cancelled: impl Fn() -> bool,
) -> Result<(), String> {
    let home = PathBuf::from(env::var_os("HOME").ok_or("Pasta pessoal indisponível.")?);
    progress("checking", "Verificando a instalação oficial do Kiri…");
    let app = [
        PathBuf::from("/Applications/Kiri.app"),
        home.join("Applications/Kiri.app"),
    ]
    .into_iter()
    .find(|app| app.join("Contents/MacOS/kiri").is_file())
    .ok_or("Instale o Kiri oficial em Aplicativos, abra-o e tente novamente.")?;
    let cli = app.join("Contents/MacOS/kiri");
    let socket = home.join(".kiri/run/docker.sock");
    if cancelled() {
        return Err("Preparação do Kiri cancelada.".into());
    }
    if ready(&cli, &socket, &cancelled) {
        return Ok(());
    }
    if cancelled() {
        return Err("Preparação do Kiri cancelada.".into());
    }
    progress(
        "runtime",
        "Abrindo o Kiri. Termine a configuração na janela dele, se solicitado.",
    );
    let status = Command::new("/usr/bin/open")
        .arg(&app)
        .status()
        .map_err(|_| "Não foi possível abrir o Kiri.")?;
    if !status.success() {
        return Err("Não foi possível abrir o Kiri.".into());
    }
    let deadline = Instant::now() + Duration::from_secs(90);
    while !cancelled() && Instant::now() < deadline {
        if ready(&cli, &socket, &cancelled) {
            return Ok(());
        }
        thread::sleep(Duration::from_millis(500));
    }
    if cancelled() {
        Err("Preparação do Kiri cancelada.".into())
    } else {
        Err("O Kiri não ficou pronto. Abra o Kiri e confirme a configuração antes de tentar novamente.".into())
    }
}
