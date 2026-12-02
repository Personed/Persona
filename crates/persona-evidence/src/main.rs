use persona_evidence::{
    copy_payload, gc, read_control, recover_root, EvidenceError, Recorder, IPC_SCHEMA,
};
use serde_json::json;
use std::{
    env,
    io::{self, BufReader, Write},
    path::PathBuf,
    process::ExitCode,
};

fn usage() -> String {
    "usage:\n  persona-evidence record --dir <execution-dir>\n  persona-evidence recover --root <evidence-root>\n  persona-evidence gc --root <evidence-root> [--max-bytes N] [--max-age-secs N]".into()
}

fn option(args: &[String], name: &str) -> Result<String, EvidenceError> {
    args.windows(2)
        .find(|pair| pair[0] == name)
        .map(|pair| pair[1].clone())
        .ok_or_else(|| EvidenceError::Message(format!("missing {name}")))
}

fn record(args: &[String]) -> Result<(), EvidenceError> {
    let dir = PathBuf::from(option(args, "--dir")?);
    let stdin = io::stdin();
    let mut input = BufReader::new(stdin.lock());
    let first = read_control(&mut input)?
        .ok_or_else(|| EvidenceError::Message("missing evidence start frame".into()))?;
    if first.kind != "start" || first.bytes != 0 {
        return Err(EvidenceError::Message(
            "first evidence frame must be start without payload".into(),
        ));
    }
    let meta = first
        .execution
        .ok_or_else(|| EvidenceError::Message("start frame lacks execution metadata".into()))?;
    let mut recorder = Recorder::create(&dir, meta)?;
    let mut out = io::stdout().lock();
    writeln!(out, "{}", json!({"v":1,"type":"ready","schema":IPC_SCHEMA}))?;
    out.flush()?;
    loop {
        let Some(frame) = read_control(&mut input)? else {
            let manifest = recorder.finish(
                "interrupted",
                None,
                Some("input ended without finish".into()),
            )?;
            writeln!(
                out,
                "{}",
                json!({"v":1,"type":"finished","status":manifest.status,"manifest":dir.join("manifest.json")})
            )?;
            return Ok(());
        };
        match frame.kind.as_str() {
            "event" => {
                if frame.bytes != 0 {
                    return Err(EvidenceError::Message(
                        "event frames do not carry binary payload".into(),
                    ));
                }
                let kind = if frame.event_type.is_empty() {
                    "event"
                } else {
                    frame.event_type.as_str()
                };
                recorder.event(kind, frame.data, frame.time_unix_ms)?;
            }
            "stream" => {
                if frame.stream != "stdout" && frame.stream != "stderr" {
                    return Err(EvidenceError::Message(
                        "stream frame must name stdout or stderr".into(),
                    ));
                }
                let stream = frame.stream.clone();
                copy_payload(&mut input, frame.bytes, |chunk| {
                    recorder.stream(&stream, chunk)
                })?;
            }
            "artifact" => {
                let artifact = frame.artifact.ok_or_else(|| {
                    EvidenceError::Message("artifact frame lacks metadata".into())
                })?;
                recorder.artifact(artifact, frame.bytes, &mut input)?;
            }
            "finish" => {
                if frame.bytes != 0 {
                    return Err(EvidenceError::Message(
                        "finish frames do not carry binary payload".into(),
                    ));
                }
                let status = if frame.status.is_empty() {
                    "complete"
                } else {
                    frame.status.as_str()
                };
                let manifest = recorder.finish(status, frame.exit_code, frame.error)?;
                writeln!(
                    out,
                    "{}",
                    json!({"v":1,"type":"finished","status":manifest.status,"manifest":dir.join("manifest.json")})
                )?;
                out.flush()?;
                return Ok(());
            }
            other => {
                return Err(EvidenceError::Message(format!(
                    "unknown evidence frame type {other}"
                )))
            }
        }
    }
}

fn recover(args: &[String]) -> Result<(), EvidenceError> {
    let root = PathBuf::from(option(args, "--root")?);
    let count = recover_root(&root)?;
    println!("{}", json!({"recovered":count}));
    Ok(())
}

fn collect_gc(args: &[String]) -> Result<(), EvidenceError> {
    let root = PathBuf::from(option(args, "--root")?);
    let max_bytes = args
        .windows(2)
        .find(|pair| pair[0] == "--max-bytes")
        .and_then(|pair| pair[1].parse::<u64>().ok())
        .unwrap_or(0);
    let max_age = args
        .windows(2)
        .find(|pair| pair[0] == "--max-age-secs")
        .and_then(|pair| pair[1].parse::<u64>().ok())
        .unwrap_or(0);
    let (removed, freed) = gc(&root, max_bytes, max_age)?;
    println!("{}", json!({"removed":removed,"freedBytes":freed}));
    Ok(())
}

fn run() -> Result<(), EvidenceError> {
    let args = env::args().skip(1).collect::<Vec<_>>();
    match args.first().map(String::as_str) {
        Some("record") => record(&args),
        Some("recover") => recover(&args),
        Some("gc") => collect_gc(&args),
        _ => Err(EvidenceError::Message(usage())),
    }
}

fn main() -> ExitCode {
    match run() {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("persona-evidence: {error}");
            ExitCode::from(2)
        }
    }
}
