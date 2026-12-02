use std::{
    env,
    fs::{self, DirBuilder, File, OpenOptions},
    io,
    os::{
        fd::AsRawFd,
        unix::{
            ffi::OsStrExt,
            fs::{DirBuilderExt, FileTypeExt, MetadataExt, OpenOptionsExt},
            net::UnixStream,
        },
    },
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::{Arc, Mutex, Weak},
    thread,
    time::{Duration, Instant},
};

static ENGINE: Mutex<Weak<Engine>> = Mutex::new(Weak::new());

struct Runtime {
    home: PathBuf,
    executable: PathBuf,
    tools: PathBuf,
    state: PathBuf,
    socket: PathBuf,
}

impl Runtime {
    fn resolve() -> Result<Self, String> {
        let home = PathBuf::from(env::var_os("HOME").ok_or("Pasta pessoal indisponível.")?)
            .canonicalize()
            .map_err(|_| "Pasta pessoal indisponível.")?;
        let resources = crate::layout::base();
        let contents = resources
            .parent()
            .ok_or("Instalação do Persona incompleta.")?
            .join("Helpers/PersonaKiri.app/Contents");
        let executable = contents.join("MacOS/kiri");
        let tools = contents.join("Resources/bin");
        if !executable.is_file()
            || !tools.join("docker").is_file()
            || !tools.join("cli-plugins/docker-compose").is_file()
        {
            return Err(
                "A instalação do Persona está incompleta. Reinstale pelo DMG do Persona.".into(),
            );
        }
        let state = home.join(".kiri-persona");
        let socket = state.join("run/docker.sock");
        // Darwin's sockaddr_un.sun_path is 104 bytes including the terminator.
        if socket.as_os_str().as_bytes().len() >= 104 {
            return Err(
                "O caminho da pasta pessoal é longo demais para o motor isolado do Persona.".into(),
            );
        }
        Ok(Self {
            home,
            executable,
            tools,
            state,
            socket,
        })
    }

    fn configure(&self, command: &mut Command) {
        let path = env::join_paths([
            self.executable
                .parent()
                .expect("embedded executable parent"),
            self.tools.as_path(),
            Path::new("/usr/bin"),
            Path::new("/bin"),
            Path::new("/usr/sbin"),
            Path::new("/sbin"),
        ])
        .expect("valid embedded runtime PATH");
        command
            .env_clear()
            .env("HOME", &self.home)
            .env("KIRI_SOCKET", &self.socket)
            .env("KIRI_DATA_DIR", self.state.join("data"))
            .env("KIRI_NO_FINDER", "1")
            .env("PERSONA_EMBEDDED_KIRI", &self.executable)
            .env("DOCKER_CONFIG", self.state.join("cli"))
            .env("PATH", path)
            .env_remove("DOCKER_HOST")
            .env_remove("DOCKER_CONTEXT")
            .env_remove("BUILDX_BUILDER")
            .env_remove("KIRI_HTTP_PORT")
            .env_remove("KIRI_HTTPS_PORT");
        if std::env::args().any(|arg| arg == "--kiri-smoke-test") {
            command.env("PERSONA_KIRI_SMOKE", "1");
        }
    }

    fn prepare(&self) -> io::Result<File> {
        for dir in [
            &self.state,
            &self.state.join("run"),
            &self.state.join("data"),
            &self.state.join("cli"),
        ] {
            match DirBuilder::new().mode(0o700).create(dir) {
                Ok(()) => (),
                Err(e) if e.kind() == io::ErrorKind::AlreadyExists => (),
                Err(e) => return Err(e),
            }
            let metadata = fs::symlink_metadata(dir)?;
            if !metadata.is_dir()
                || metadata.uid() != unsafe { libc::geteuid() }
                || metadata.mode() & 0o077 != 0
            {
                return Err(io::Error::other(
                    "private engine directory not owned or not private",
                ));
            }
        }
        let lock = OpenOptions::new()
            .read(true)
            .write(true)
            .create(true)
            .truncate(false)
            .mode(0o600)
            .custom_flags(libc::O_NOFOLLOW)
            .open(self.state.join("persona.lock"))?;
        if !lock.metadata()?.is_file()
            || unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } != 0
        {
            return Err(io::Error::other("private engine already in use"));
        }
        match fs::symlink_metadata(&self.socket) {
            Ok(metadata) if !metadata.file_type().is_socket() => {
                return Err(io::Error::other("unsafe private socket path"));
            }
            Ok(_) if UnixStream::connect(&self.socket).is_ok() => {
                return Err(io::Error::other("engine already listening"));
            }
            Ok(_) => (),
            Err(error) if error.kind() == io::ErrorKind::NotFound => (),
            Err(error) => return Err(error),
        }
        // Docker CLI discovers Compose at this private home. Never touch the
        // user's Docker contexts, CLI plugins, shell or login configuration.
        let config = self.state.join("cli/config.json");
        let mut file = OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(false)
            .mode(0o600)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
            .open(config)?;
        let metadata = file.metadata()?;
        if !metadata.is_file()
            || metadata.nlink() != 1
            || metadata.uid() != unsafe { libc::geteuid() }
            || metadata.mode() & 0o077 != 0
        {
            return Err(io::Error::other("unsafe private Docker configuration"));
        }
        file.set_len(0)?;
        serde_json::to_writer(
            &mut file,
            &serde_json::json!({"cliPluginsExtraDirs": [self.tools.join("cli-plugins")]}),
        )?;
        Ok(lock)
    }

    fn ready(&self) -> bool {
        fs::symlink_metadata(&self.socket).is_ok_and(|m| m.file_type().is_socket())
            && Command::new("/usr/bin/curl")
                .env_clear()
                .args(["--noproxy", "*", "-fsS", "--max-time", "1", "--unix-socket"])
                .arg(&self.socket)
                .arg("http://localhost/_ping")
                .stderr(Stdio::null())
                .output()
                .is_ok_and(|result| result.status.success() && result.stdout == b"OK")
    }
}

pub struct Engine {
    runtime: Runtime,
    child: Mutex<Child>,
    // Release only after the process is reaped.
    _lock: File,
}

impl Engine {
    pub fn configure(&self, command: &mut Command) {
        self.runtime.configure(command);
    }
}

impl Drop for Engine {
    fn drop(&mut self) {
        let child = self.child.get_mut().unwrap();
        if matches!(child.try_wait(), Ok(Some(_))) {
            return;
        }
        unsafe { libc::kill(child.id() as libc::pid_t, libc::SIGTERM) };
        for _ in 0..150 {
            if matches!(child.try_wait(), Ok(Some(_))) {
                return;
            }
            thread::sleep(Duration::from_millis(100));
        }
        let _ = child.kill();
        let _ = child.wait();
    }
}

pub fn ensure_ready(
    progress: impl Fn(&str, &str),
    cancelled: impl Fn() -> bool,
) -> Result<Arc<Engine>, String> {
    let mut current = ENGINE.lock().unwrap();
    if cancelled() {
        return Err("Preparação do ambiente isolado cancelada.".into());
    }
    if let Some(engine) = current.upgrade() {
        if engine.runtime.ready() {
            return Ok(engine);
        }
        return Err("O motor isolado parou. Feche o Persona e tente novamente.".into());
    }
    progress("runtime", "Iniciando o motor isolado incluído no Persona…");
    let runtime = Runtime::resolve()?;
    crate::maintenance::check_embedded_kiri_profile(&runtime.socket)?;
    let lock = runtime.prepare().map_err(|error| {
        eprintln!("Persona embedded Kiri setup: {error}");
        "Não foi possível acessar o ambiente isolado. Feche outras janelas do Persona e tente novamente."
    })?;
    let mut command = Command::new(&runtime.executable);
    command.env_clear();
    runtime.configure(&mut command);
    let child = command
        .arg("daemon")
        // A cold first-use Compose start can take over a minute to prepare.
        // Keep the private VM warm across that gap without disabling idle sleep.
        .env("KIRI_IDLE_SECS", "300")
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(if std::env::args().any(|arg| arg == "--kiri-smoke-test") {
            Stdio::inherit()
        } else {
            Stdio::null()
        })
        .spawn()
        .map_err(|_| "Não foi possível iniciar o motor isolado do Persona.")?;
    let engine = Arc::new(Engine {
        runtime,
        child: Mutex::new(child),
        _lock: lock,
    });
    let deadline = Instant::now() + Duration::from_secs(30);
    while !cancelled() && Instant::now() < deadline {
        if !matches!(engine.child.lock().unwrap().try_wait(), Ok(None)) {
            break;
        }
        if engine.runtime.ready() {
            *current = Arc::downgrade(&engine);
            return Ok(engine);
        }
        thread::sleep(Duration::from_millis(200));
    }
    if cancelled() {
        Err("Preparação do ambiente isolado cancelada.".into())
    } else {
        Err("O motor isolado não iniciou. Verifique se o Mac aceita virtualização e tente novamente.".into())
    }
}
