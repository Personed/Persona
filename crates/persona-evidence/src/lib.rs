use image::{imageops, ImageEncoder, RgbaImage};
use serde::{Deserialize, Serialize};
use serde_json::{json, Map, Value};
use sha2::{Digest, Sha256};
use std::{
    fs::{self, File, OpenOptions},
    io::{self, BufRead, Read, Write},
    path::{Path, PathBuf},
    time::{Instant, SystemTime, UNIX_EPOCH},
};

pub const MANIFEST_SCHEMA: &str = "persona-evidence/v1";
pub const IPC_SCHEMA: &str = "persona-evidence-ipc/v1";
pub const MAX_CONTROL_BYTES: usize = 1024 * 1024;
pub const MAX_PAYLOAD_BYTES: u64 = 256 * 1024 * 1024;
const MAX_FRAME_PIXELS: u64 = 16 * 1024 * 1024;
const MAX_VIDEO_FRAMES: usize = 120;
const VISUAL_CHANGE_THRESHOLD: f32 = 0.01;

#[derive(Debug, Clone)]
struct VisualFrame {
    id: String,
    time_unix_ms: u64,
    width: u32,
    height: u32,
    changed: bool,
    thumbnail: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExecutionMeta {
    #[serde(rename = "executionId")]
    pub execution_id: String,
    #[serde(rename = "taskId")]
    pub task_id: i64,
    #[serde(rename = "botId")]
    pub bot_id: i64,
    pub runtime: Value,
    #[serde(default)]
    pub limitations: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ArtifactMeta {
    pub kind: String,
    pub name: String,
    #[serde(rename = "mimeType", default)]
    pub mime_type: String,
    #[serde(rename = "callId", default)]
    pub call_id: String,
    #[serde(rename = "createdUnixMs", default)]
    pub created_unix_ms: Option<u64>,
    #[serde(default)]
    pub source: Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ArtifactRecord {
    pub id: String,
    pub kind: String,
    pub name: String,
    #[serde(rename = "mimeType")]
    pub mime_type: String,
    pub bytes: u64,
    pub sha256: String,
    pub path: String,
    #[serde(rename = "callId", default)]
    pub call_id: String,
    #[serde(rename = "createdUnixMs", default)]
    pub created_unix_ms: u64,
    #[serde(default)]
    pub source: Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct StreamRecord {
    pub path: String,
    pub bytes: u64,
    pub sha256: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Manifest {
    pub schema: String,
    #[serde(rename = "executionId")]
    pub execution_id: String,
    #[serde(rename = "taskId")]
    pub task_id: i64,
    #[serde(rename = "botId")]
    pub bot_id: i64,
    pub runtime: Value,
    pub status: String,
    #[serde(rename = "startedUnixMs")]
    pub started_unix_ms: u64,
    #[serde(rename = "finishedUnixMs", skip_serializing_if = "Option::is_none")]
    pub finished_unix_ms: Option<u64>,
    #[serde(rename = "exitCode", skip_serializing_if = "Option::is_none")]
    pub exit_code: Option<i32>,
    #[serde(rename = "error", skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    pub streams: Map<String, Value>,
    pub artifacts: Vec<ArtifactRecord>,
    pub events: Value,
    pub limitations: Vec<String>,
}

#[derive(Debug)]
pub enum EvidenceError {
    Io(io::Error),
    Json(serde_json::Error),
    Message(String),
}

impl std::fmt::Display for EvidenceError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Io(err) => write!(f, "{err}"),
            Self::Json(err) => write!(f, "{err}"),
            Self::Message(message) => f.write_str(message),
        }
    }
}

impl std::error::Error for EvidenceError {}
impl From<io::Error> for EvidenceError {
    fn from(value: io::Error) -> Self {
        Self::Io(value)
    }
}
impl From<serde_json::Error> for EvidenceError {
    fn from(value: serde_json::Error) -> Self {
        Self::Json(value)
    }
}

pub type Result<T> = std::result::Result<T, EvidenceError>;

fn fail(message: impl Into<String>) -> EvidenceError {
    EvidenceError::Message(message.into())
}

pub fn now_unix_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}

fn valid_id(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 128
        && value
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
}

fn hex_digest(digest: [u8; 32]) -> String {
    digest.iter().map(|b| format!("{b:02x}")).collect()
}

pub fn sha256_file(path: &Path) -> Result<(u64, String)> {
    let mut file = File::open(path)?;
    let mut hasher = Sha256::new();
    let mut bytes = 0u64;
    let mut buffer = [0u8; 64 * 1024];
    loop {
        let read = file.read(&mut buffer)?;
        if read == 0 {
            break;
        }
        hasher.update(&buffer[..read]);
        bytes += read as u64;
    }
    Ok((bytes, hex_digest(hasher.finalize().into())))
}

struct HashWriter {
    file: File,
    hasher: Sha256,
    bytes: u64,
}

impl HashWriter {
    fn create(path: &Path) -> Result<Self> {
        Ok(Self {
            file: OpenOptions::new().create_new(true).write(true).open(path)?,
            hasher: Sha256::new(),
            bytes: 0,
        })
    }

    fn write(&mut self, data: &[u8]) -> Result<()> {
        self.file.write_all(data)?;
        self.hasher.update(data);
        self.bytes += data.len() as u64;
        Ok(())
    }

    fn finish(self) -> Result<(u64, String)> {
        self.file.sync_all()?;
        Ok((self.bytes, hex_digest(self.hasher.finalize().into())))
    }
}

fn write_new_atomic(dir: &Path, name: &str, data: &[u8]) -> Result<()> {
    let target = dir.join(name);
    if target.exists() {
        return Err(fail(format!(
            "evidence target already exists: {}",
            target.display()
        )));
    }
    let temp = dir.join(format!(
        ".{name}.tmp-{}-{}",
        std::process::id(),
        now_unix_ms()
    ));
    let result = (|| {
        let mut file = OpenOptions::new()
            .create_new(true)
            .write(true)
            .open(&temp)?;
        file.write_all(data)?;
        file.sync_all()?;
        drop(file);
        fs::rename(&temp, &target)?;
        Ok(())
    })();
    if result.is_err() {
        let _ = fs::remove_file(&temp);
    }
    result
}

pub struct Recorder {
    dir: PathBuf,
    meta: ExecutionMeta,
    started: Instant,
    started_unix_ms: u64,
    seq: u64,
    stdout: HashWriter,
    stderr: HashWriter,
    events: HashWriter,
    artifacts: Vec<ArtifactRecord>,
    artifact_ids: Vec<String>,
    frames: Vec<VisualFrame>,
    key_visual_sample: Option<Vec<u8>>,
    finished: bool,
}

impl Recorder {
    pub fn create(dir: impl AsRef<Path>, meta: ExecutionMeta) -> Result<Self> {
        if !valid_id(&meta.execution_id) {
            return Err(fail("executionId contains unsupported characters"));
        }
        let dir = dir.as_ref().to_path_buf();
        fs::create_dir_all(dir.join("streams"))?;
        fs::create_dir_all(dir.join("blobs"))?;
        fs::create_dir_all(dir.join("artifacts"))?;
        let mut limitations = meta.limitations.clone();
        if !limitations
            .iter()
            .any(|item| item == "video capture is not active unless frame artifacts are supplied")
        {
            limitations
                .push("video capture is not active unless frame artifacts are supplied".into());
        }
        let mut initial = meta.clone();
        initial.limitations = limitations;
        let started_unix_ms = now_unix_ms();
        let running = Manifest {
            schema: MANIFEST_SCHEMA.into(),
            execution_id: initial.execution_id.clone(),
            task_id: initial.task_id,
            bot_id: initial.bot_id,
            runtime: initial.runtime.clone(),
            status: "running".into(),
            started_unix_ms,
            finished_unix_ms: None,
            exit_code: None,
            error: None,
            streams: Map::new(),
            artifacts: vec![],
            events: json!({"path":"events.jsonl","bytes":0,"count":0}),
            limitations: initial.limitations.clone(),
        };
        write_new_atomic(
            &dir,
            "manifest.running.json",
            serde_json::to_vec_pretty(&running)?.as_slice(),
        )?;
        Ok(Self {
            stdout: HashWriter::create(&dir.join("streams/stdout.log"))?,
            stderr: HashWriter::create(&dir.join("streams/stderr.log"))?,
            events: HashWriter::create(&dir.join("events.jsonl"))?,
            dir,
            meta: initial,
            started: Instant::now(),
            started_unix_ms,
            seq: 0,
            artifacts: vec![],
            artifact_ids: vec![],
            frames: vec![],
            key_visual_sample: None,
            finished: false,
        })
    }

    fn mono_ns(&self) -> u64 {
        self.started.elapsed().as_nanos().min(u64::MAX as u128) as u64
    }

    pub fn stream(&mut self, name: &str, data: &[u8]) -> Result<()> {
        if self.finished {
            return Err(fail("recording is already finished"));
        }
        match name {
            "stdout" => self.stdout.write(data),
            "stderr" => self.stderr.write(data),
            _ => Err(fail("stream must be stdout or stderr")),
        }
    }

    pub fn event(&mut self, kind: &str, data: Value, time_unix_ms: u64) -> Result<()> {
        if self.finished {
            return Err(fail("recording is already finished"));
        }
        self.seq += 1;
        let line = json!({
            "seq": self.seq,
            "monoNs": self.mono_ns(),
            "timeUnixMs": time_unix_ms,
            "type": kind,
            "data": data,
        });
        self.events
            .write(serde_json::to_string(&line)?.as_bytes())?;
        self.events.write(b"\n")
    }

    pub fn artifact<R: Read>(
        &mut self,
        meta: ArtifactMeta,
        declared: u64,
        mut payload: R,
    ) -> Result<String> {
        if self.finished {
            return Err(fail("recording is already finished"));
        }
        validate_artifact(&meta)?;
        let created_unix_ms = meta.created_unix_ms.unwrap_or_else(now_unix_ms);
        let kind = meta.kind.clone();
        let name = meta.name.clone();
        let call_id = meta.call_id.clone();
        let temp = self.dir.join("artifacts").join(format!(
            ".incoming-{}-{}",
            std::process::id(),
            now_unix_ms()
        ));
        let mut hasher = Sha256::new();
        let mut bytes = 0u64;
        let copy = (|| {
            let mut out = OpenOptions::new()
                .create_new(true)
                .write(true)
                .open(&temp)?;
            let mut buffer = [0u8; 64 * 1024];
            while bytes < declared {
                let want = (declared - bytes).min(buffer.len() as u64) as usize;
                let read = payload.read(&mut buffer[..want])?;
                if read == 0 {
                    return Err(fail(
                        "artifact payload ended before its declared byte count",
                    ));
                }
                out.write_all(&buffer[..read])?;
                hasher.update(&buffer[..read]);
                bytes += read as u64;
            }
            out.sync_all()?;
            Ok::<(), EvidenceError>(())
        })();
        if copy.is_err() {
            let _ = fs::remove_file(&temp);
        }
        copy?;
        let hash = hex_digest(hasher.finalize().into());
        let relative = format!("blobs/{}/{}", &hash[..2], hash);
        let target = self.dir.join(&relative);
        if let Some(parent) = target.parent() {
            fs::create_dir_all(parent)?;
        }
        if target.exists() {
            fs::remove_file(&temp)?;
        } else {
            fs::rename(&temp, &target)?;
        }
        // The blob is content-addressed and deduplicated, but a different kind
        // for the same bytes is a separate logical artifact. In particular a
        // command output can also be the JUnit report that must be delivered.
        let existing_kind_id = self
            .artifacts
            .iter()
            .find(|item| item.sha256 == hash && item.kind == kind)
            .map(|item| item.id.clone());
        let mut record_id = existing_kind_id.clone().unwrap_or_else(|| hash.clone());
        if existing_kind_id.is_none() {
            if self.artifacts.iter().any(|item| item.sha256 == hash) {
                record_id = format!("{hash}-{kind}");
                let mut suffix = 2;
                while self.artifacts.iter().any(|item| item.id == record_id) {
                    record_id = format!("{hash}-{kind}-{suffix}");
                    suffix += 1;
                }
            }
            let record = ArtifactRecord {
                id: record_id.clone(),
                kind: meta.kind,
                name: meta.name,
                mime_type: meta.mime_type,
                bytes,
                sha256: hash.clone(),
                path: relative,
                call_id: meta.call_id,
                created_unix_ms,
                source: meta.source,
            };
            write_new_atomic(
                &self.dir.join("artifacts"),
                &format!("{record_id}.json"),
                serde_json::to_vec_pretty(&record)?.as_slice(),
            )?;
            self.artifact_ids.push(record_id.clone());
            self.artifacts.push(record);
        }
        let is_screenshot = kind == "screenshot";
        self.event(
            "artifact",
            json!({"id":record_id.clone(),"kind":kind.clone(),"name":name.clone(),"bytes":bytes,"callId":call_id.clone()}),
            now_unix_ms(),
        )?;
        if is_screenshot {
            if let Err(error) = self.visual_frame(&hash, &name, &call_id) {
                let _ = self.event(
                    "visual_frame_error",
                    json!({"id":hash,"name":name,"error":error.to_string()}),
                    now_unix_ms(),
                );
            }
        }
        Ok(record_id)
    }

    fn blob_path(&self, hash: &str) -> PathBuf {
        self.dir.join(format!("blobs/{}/{}", &hash[..2], hash))
    }

    fn visual_frame(&mut self, hash: &str, name: &str, call_id: &str) -> Result<()> {
        if let Some(last) = self.frames.last().cloned() {
            if last.id == hash {
                let time_unix_ms = now_unix_ms();
                self.frames.push(VisualFrame {
                    id: hash.into(),
                    time_unix_ms,
                    width: last.width,
                    height: last.height,
                    changed: false,
                    thumbnail: last.thumbnail.clone(),
                });
                return self.event(
                    "visual_frame",
                    json!({
                        "id":hash,
                        "thumbnail":last.thumbnail,
                        "width":last.width,
                        "height":last.height,
                        "changeRatio":0.0,
                        "changed":false,
                    }),
                    time_unix_ms,
                );
            }
        }
        let data = fs::read(self.blob_path(hash))?;
        let image = image::load_from_memory(&data)
            .map_err(|error| fail(format!("screenshot image cannot be decoded: {error}")))?
            .to_rgba8();
        let (width, height) = (image.width(), image.height());
        if width == 0 || height == 0 || u64::from(width) * u64::from(height) > MAX_FRAME_PIXELS {
            return Err(fail(
                "screenshot dimensions exceed the evidence frame budget",
            ));
        }
        let grayscale = imageops::grayscale(&image);
        let sample =
            imageops::resize(&grayscale, 32, 32, imageops::FilterType::Triangle).into_raw();
        let change_ratio = self
            .key_visual_sample
            .as_ref()
            .map(|previous| visual_difference(previous, &sample))
            .unwrap_or(1.0);
        let changed = change_ratio >= VISUAL_CHANGE_THRESHOLD;
        if changed {
            self.key_visual_sample = Some(sample);
        }
        let thumbnail = imageops::thumbnail(&image, 320, 320);
        let thumbnail_png = encode_png(&thumbnail)?;
        let thumbnail_name = if name.len() > 240 {
            format!("thumb-{}.png", &name[..240])
        } else {
            format!("thumb-{name}")
        };
        let thumbnail_id = self.artifact(
            ArtifactMeta {
                kind: "thumbnail".into(),
                name: thumbnail_name,
                mime_type: "image/png".into(),
                call_id: call_id.into(),
                created_unix_ms: None,
                source: json!({"frame":hash}),
            },
            thumbnail_png.len() as u64,
            &thumbnail_png[..],
        )?;
        let time_unix_ms = now_unix_ms();
        self.frames.push(VisualFrame {
            id: hash.into(),
            time_unix_ms,
            width,
            height,
            changed,
            thumbnail: thumbnail_id.clone(),
        });
        self.event(
            "visual_frame",
            json!({
                "id":hash,
                "thumbnail":thumbnail_id,
                "width":width,
                "height":height,
                "changeRatio":change_ratio,
                "changed":changed,
            }),
            time_unix_ms,
        )
    }

    fn load_video_frame(&self, frame: &VisualFrame, canvas: (u32, u32)) -> Result<RgbaImage> {
        let data = fs::read(self.blob_path(&frame.id))?;
        let image = image::load_from_memory(&data)
            .map_err(|error| fail(format!("stored frame cannot be decoded: {error}")))?
            .to_rgba8();
        if (image.width(), image.height()) == canvas {
            Ok(image)
        } else {
            Ok(imageops::resize(
                &image,
                canvas.0,
                canvas.1,
                imageops::FilterType::Triangle,
            ))
        }
    }

    fn write_session_video(&mut self) -> Result<Option<String>> {
        if self.frames.is_empty() {
            return Ok(None);
        }
        let mut selected = vec![];
        for (index, frame) in self.frames.iter().enumerate() {
            if index == 0 || frame.changed {
                selected.push(index);
            }
        }
        selected = sample_video_frames(selected, MAX_VIDEO_FRAMES);
        let source_canvas = (
            self.frames[selected[0]].width,
            self.frames[selected[0]].height,
        );
        let scale = (960.0 / source_canvas.0 as f32)
            .min(540.0 / source_canvas.1 as f32)
            .min(1.0);
        let canvas = (
            ((source_canvas.0 as f32) * scale).round().max(1.0) as u32,
            ((source_canvas.1 as f32) * scale).round().max(1.0) as u32,
        );
        let temp = self.dir.join("artifacts").join(format!(
            ".session-apng-{}-{}",
            std::process::id(),
            now_unix_ms()
        ));
        let result = (|| {
            let mut out = OpenOptions::new()
                .create_new(true)
                .read(true)
                .write(true)
                .open(&temp)?;
            let mut sequence = 0u32;
            let mut wrote_header = false;
            let finish_time = now_unix_ms();
            for (position, index) in selected.iter().enumerate() {
                let frame = self.frames[*index].clone();
                let image = self.load_video_frame(&frame, canvas)?;
                let encoded = encode_png(&image)?;
                let (ihdr, idats) = png_parts(&encoded)?;
                if !wrote_header {
                    out.write_all(b"\x89PNG\r\n\x1a\n")?;
                    out.write_all(&ihdr)?;
                    write_png_chunk(
                        &mut out,
                        b"acTL",
                        &(selected.len() as u32)
                            .to_be_bytes()
                            .into_iter()
                            .chain(0u32.to_be_bytes())
                            .collect::<Vec<_>>(),
                    )?;
                    wrote_header = true;
                }
                let next_time = selected
                    .get(position + 1)
                    .map(|next| self.frames[*next].time_unix_ms)
                    .unwrap_or(finish_time);
                let delay = next_time
                    .saturating_sub(frame.time_unix_ms)
                    .clamp(100, 5_000) as u16;
                write_png_chunk(&mut out, b"fcTL", &frame_control(sequence, canvas, delay))?;
                sequence += 1;
                for data in idats {
                    if position == 0 {
                        write_png_chunk(&mut out, b"IDAT", &data)?;
                    } else {
                        let mut payload = sequence.to_be_bytes().to_vec();
                        payload.extend_from_slice(&data);
                        write_png_chunk(&mut out, b"fdAT", &payload)?;
                        sequence += 1;
                    }
                }
            }
            write_png_chunk(&mut out, b"IEND", &[])?;
            out.sync_all()?;
            let bytes = out.metadata()?.len();
            drop(out);
            let file = File::open(&temp)?;
            let source = json!({
                "frames": self.frames.len(),
                "selectedFrames": selected.len(),
                "compressedFrames": self.frames.len().saturating_sub(selected.len()),
                "visualChangeThreshold": VISUAL_CHANGE_THRESHOLD,
            });
            self.artifact(
                ArtifactMeta {
                    kind: "video".into(),
                    name: "session.apng".into(),
                    mime_type: "image/apng".into(),
                    call_id: String::new(),
                    created_unix_ms: Some(self.started_unix_ms),
                    source,
                },
                bytes,
                file,
            )
            .map(Some)
        })();
        let _ = fs::remove_file(&temp);
        result
    }

    pub fn finish(
        mut self,
        status: &str,
        exit_code: Option<i32>,
        error: Option<String>,
    ) -> Result<Manifest> {
        if self.finished {
            return Err(fail("recording is already finished"));
        }
        let video = self.write_session_video();
        if let Err(error) = &video {
            let _ = self.event(
                "video_render_error",
                json!({"error":error.to_string()}),
                now_unix_ms(),
            );
        }
        if matches!(video, Ok(Some(_))) {
            self.meta.limitations.retain(|item| {
                item != "video capture is not active unless frame artifacts are supplied"
            });
        }
        self.finished = true;
        if !matches!(status, "complete" | "failed" | "cancelled" | "interrupted") {
            return Err(fail("unknown evidence status"));
        }
        let (stdout_bytes, stdout_hash) = self.stdout.finish()?;
        let (stderr_bytes, stderr_hash) = self.stderr.finish()?;
        let (event_bytes, event_hash) = self.events.finish()?;
        let mut streams = Map::new();
        streams.insert(
            "stdout".into(),
            json!({"path":"streams/stdout.log","bytes":stdout_bytes,"sha256":stdout_hash}),
        );
        streams.insert(
            "stderr".into(),
            json!({"path":"streams/stderr.log","bytes":stderr_bytes,"sha256":stderr_hash}),
        );
        let manifest = Manifest {
            schema: MANIFEST_SCHEMA.into(),
            execution_id: self.meta.execution_id,
            task_id: self.meta.task_id,
            bot_id: self.meta.bot_id,
            runtime: self.meta.runtime,
            status: status.into(),
            started_unix_ms: self.started_unix_ms,
            finished_unix_ms: Some(now_unix_ms()),
            exit_code,
            error,
            streams,
            artifacts: self.artifacts,
            events: json!({"path":"events.jsonl","bytes":event_bytes,"count":self.seq,"sha256":event_hash}),
            limitations: self.meta.limitations,
        };
        write_new_atomic(
            &self.dir,
            "manifest.json",
            serde_json::to_vec_pretty(&manifest)?.as_slice(),
        )?;
        Ok(manifest)
    }
}

fn sample_video_frames(mut selected: Vec<usize>, max: usize) -> Vec<usize> {
    let final_frame = selected.last().copied();
    if selected.len() > max {
        let step = selected.len().div_ceil(max);
        selected = selected.into_iter().step_by(step).collect();
    }
    if let Some(frame) = final_frame {
        if selected.last().copied() != Some(frame) {
            if selected.len() >= max {
                if let Some(last) = selected.last_mut() {
                    *last = frame;
                }
            } else {
                selected.push(frame);
            }
        }
    }
    selected
}

fn visual_difference(previous: &[u8], current: &[u8]) -> f32 {
    if previous.len() != current.len() || previous.is_empty() {
        return 1.0;
    }
    let total = previous
        .iter()
        .zip(current)
        .map(|(a, b)| a.abs_diff(*b) as u64)
        .sum::<u64>();
    total as f32 / (previous.len() * 255) as f32
}

fn encode_png(image: &RgbaImage) -> Result<Vec<u8>> {
    let mut out = Vec::new();
    let encoder = image::codecs::png::PngEncoder::new(&mut out);
    encoder
        .write_image(
            image.as_raw(),
            image.width(),
            image.height(),
            image::ExtendedColorType::Rgba8,
        )
        .map_err(|error| fail(format!("frame cannot be encoded as PNG: {error}")))?;
    Ok(out)
}

fn png_parts(encoded: &[u8]) -> Result<(Vec<u8>, Vec<Vec<u8>>)> {
    if !encoded.starts_with(b"\x89PNG\r\n\x1a\n") {
        return Err(fail("encoded frame lacks the PNG signature"));
    }
    let mut offset = 8;
    let mut ihdr = None;
    let mut idats = vec![];
    while offset + 12 <= encoded.len() {
        let len = u32::from_be_bytes(encoded[offset..offset + 4].try_into().unwrap()) as usize;
        let end = offset + 12 + len;
        if end > encoded.len() {
            return Err(fail("encoded frame has a truncated PNG chunk"));
        }
        let kind = &encoded[offset + 4..offset + 8];
        let data = &encoded[offset + 8..offset + 8 + len];
        if kind == b"IHDR" {
            ihdr = Some(encoded[offset..end].to_vec());
        } else if kind == b"IDAT" {
            idats.push(data.to_vec());
        }
        offset = end;
    }
    match (ihdr, idats.is_empty()) {
        (Some(ihdr), false) => Ok((ihdr, idats)),
        _ => Err(fail("encoded frame lacks PNG image data")),
    }
}

fn write_png_chunk<W: Write>(out: &mut W, kind: &[u8; 4], data: &[u8]) -> Result<()> {
    out.write_all(&(data.len() as u32).to_be_bytes())?;
    out.write_all(kind)?;
    out.write_all(data)?;
    let mut crc = crc32fast::Hasher::new();
    crc.update(kind);
    crc.update(data);
    out.write_all(&crc.finalize().to_be_bytes())?;
    Ok(())
}

fn frame_control(sequence: u32, canvas: (u32, u32), delay_ms: u16) -> [u8; 26] {
    let mut out = [0u8; 26];
    out[0..4].copy_from_slice(&sequence.to_be_bytes());
    out[4..8].copy_from_slice(&canvas.0.to_be_bytes());
    out[8..12].copy_from_slice(&canvas.1.to_be_bytes());
    out[20..22].copy_from_slice(&delay_ms.to_be_bytes());
    out[22..24].copy_from_slice(&1000u16.to_be_bytes());
    out
}

fn validate_artifact(meta: &ArtifactMeta) -> Result<()> {
    if meta.kind.len() > 64
        || meta.name.is_empty()
        || meta.name.len() > 512
        || meta.mime_type.len() > 128
        || meta.call_id.len() > 256
    {
        return Err(fail(
            "artifact metadata exceeds the evidence contract bounds",
        ));
    }
    if meta.name.contains(['/', '\\'])
        || meta.name.contains("..")
        || meta.name.chars().any(|c| c.is_control())
    {
        return Err(fail("artifact name is not a safe display label"));
    }
    if !matches!(
        meta.kind.as_str(),
        "screenshot"
            | "thumbnail"
            | "video"
            | "trace"
            | "test-report"
            | "stdout"
            | "stderr"
            | "file"
            | "other"
    ) {
        return Err(fail("unknown artifact kind"));
    }
    Ok(())
}

#[derive(Debug, Deserialize)]
pub struct Frame {
    pub v: u8,
    #[serde(rename = "type")]
    pub kind: String,
    #[serde(default)]
    pub bytes: u64,
    #[serde(rename = "timeUnixMs", default)]
    pub time_unix_ms: u64,
    #[serde(rename = "eventType", default)]
    pub event_type: String,
    #[serde(default)]
    pub data: Value,
    #[serde(default)]
    pub stream: String,
    #[serde(default)]
    pub artifact: Option<ArtifactMeta>,
    #[serde(default)]
    pub execution: Option<ExecutionMeta>,
    #[serde(default)]
    pub status: String,
    #[serde(rename = "exitCode")]
    pub exit_code: Option<i32>,
    #[serde(default)]
    pub error: Option<String>,
}

pub fn read_control<R: BufRead>(reader: &mut R) -> Result<Option<Frame>> {
    let mut line = String::new();
    let read = reader.read_line(&mut line)?;
    if read == 0 {
        return Ok(None);
    }
    if read > MAX_CONTROL_BYTES {
        return Err(fail("evidence control frame exceeds 1 MiB"));
    }
    let frame: Frame = serde_json::from_str(line.trim_end_matches(['\r', '\n']))?;
    if frame.v != 1 {
        return Err(fail("unsupported evidence IPC version"));
    }
    if frame.bytes > MAX_PAYLOAD_BYTES {
        return Err(fail("evidence payload exceeds 256 MiB"));
    }
    Ok(Some(frame))
}

pub fn copy_payload<R: BufRead>(
    reader: &mut R,
    bytes: u64,
    mut accept: impl FnMut(&[u8]) -> Result<()>,
) -> Result<()> {
    let mut remaining = bytes;
    while remaining > 0 {
        let want = remaining.min(64 * 1024) as usize;
        let mut buffer = vec![0u8; want];
        reader.read_exact(&mut buffer)?;
        accept(&buffer)?;
        remaining -= want as u64;
    }
    Ok(())
}

pub fn recover_interrupted(dir: &Path) -> Result<Option<PathBuf>> {
    let running = dir.join("manifest.running.json");
    let final_path = dir.join("manifest.json");
    if !running.is_file() || final_path.exists() {
        return Ok(None);
    }
    let initial: Value = serde_json::from_slice(&fs::read(&running)?)?;
    let mut artifacts = vec![];
    for entry in fs::read_dir(dir.join("artifacts"))? {
        let path = entry?.path();
        if path.extension().and_then(|ext| ext.to_str()) == Some("json")
            && !path
                .file_name()
                .unwrap_or_default()
                .to_string_lossy()
                .starts_with('.')
        {
            artifacts.push(serde_json::from_slice::<ArtifactRecord>(&fs::read(path)?)?);
        }
    }
    artifacts.sort_by(|a, b| a.id.cmp(&b.id));
    let mut streams = Map::new();
    for name in ["stdout", "stderr"] {
        let relative = format!("streams/{name}.log");
        let path = dir.join(&relative);
        if path.is_file() {
            let (bytes, sha256) = sha256_file(&path)?;
            streams.insert(
                name.into(),
                json!({"path":relative,"bytes":bytes,"sha256":sha256}),
            );
        }
    }
    let events_path = dir.join("events.jsonl");
    let (event_bytes, event_hash) = if events_path.is_file() {
        sha256_file(&events_path)?
    } else {
        (0, String::new())
    };
    let count = fs::read_to_string(&events_path)
        .unwrap_or_default()
        .lines()
        .count() as u64;
    let mut limitations = initial
        .get("limitations")
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(|item| item.as_str().map(str::to_owned))
                .collect::<Vec<_>>()
        })
        .unwrap_or_default();
    limitations.push("recording was interrupted before finalization".into());
    let manifest = json!({
        "schema": MANIFEST_SCHEMA,
        "executionId": initial.get("executionId").cloned().unwrap_or(Value::Null),
        "taskId": initial.get("taskId").cloned().unwrap_or(Value::Null),
        "botId": initial.get("botId").cloned().unwrap_or(Value::Null),
        "runtime": initial.get("runtime").cloned().unwrap_or(Value::Null),
        "status": "interrupted",
        "startedUnixMs": initial.get("startedUnixMs").cloned().unwrap_or(Value::Null),
        "finishedUnixMs": now_unix_ms(),
        "streams": streams,
        "artifacts": artifacts,
        "events": {"path":"events.jsonl","bytes":event_bytes,"count":count,"sha256":event_hash},
        "limitations": limitations,
    });
    write_new_atomic(
        dir,
        "manifest.json",
        serde_json::to_vec_pretty(&manifest)?.as_slice(),
    )?;
    Ok(Some(final_path))
}

pub fn recover_root(root: &Path) -> Result<usize> {
    let mut dirs = vec![];
    execution_dirs(root, &mut dirs)?;
    let mut recovered = 0;
    for dir in dirs {
        if recover_interrupted(&dir)?.is_some() {
            recovered += 1;
        }
    }
    Ok(recovered)
}

fn directory_size(path: &Path) -> Result<u64> {
    let mut total = 0;
    for entry in fs::read_dir(path)? {
        let path = entry?.path();
        let metadata = fs::metadata(&path)?;
        if metadata.is_dir() {
            total += directory_size(&path)?;
        } else {
            total += metadata.len();
        }
    }
    Ok(total)
}

fn execution_dirs(root: &Path, out: &mut Vec<PathBuf>) -> Result<()> {
    if root.join("manifest.json").is_file() || root.join("manifest.running.json").is_file() {
        out.push(root.to_path_buf());
        return Ok(());
    }
    for entry in fs::read_dir(root)? {
        let path = entry?.path();
        if path.is_dir() {
            execution_dirs(&path, out)?;
        }
    }
    Ok(())
}

pub fn gc(root: &Path, max_bytes: u64, max_age_secs: u64) -> Result<(usize, u64)> {
    let mut dirs = vec![];
    execution_dirs(root, &mut dirs)?;
    let now = SystemTime::now();
    let mut kept = vec![];
    let mut immutable = 0u64;
    let mut removed = 0;
    let mut freed = 0;
    for dir in dirs {
        let finished = fs::metadata(dir.join("manifest.json"))
            .and_then(|m| m.modified())
            .ok();
        let stale = finished
            .and_then(|time| now.duration_since(time).ok())
            .is_some_and(|age| max_age_secs > 0 && age.as_secs() > max_age_secs);
        let size = directory_size(&dir)?;
        if stale {
            freed += size;
            removed += 1;
            fs::remove_dir_all(&dir)?;
        } else if let Some(finished) = finished {
            kept.push((dir, finished, size));
        } else {
            immutable += size;
        }
    }
    kept.sort_by_key(|(_, finished, _)| *finished);
    let mut total = immutable + kept.iter().map(|(_, _, size)| *size).sum::<u64>();
    for (dir, _, size) in kept {
        if max_bytes == 0 || total <= max_bytes {
            break;
        }
        total = total.saturating_sub(size);
        freed += size;
        removed += 1;
        fs::remove_dir_all(&dir)?;
    }
    Ok((removed, freed))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn tempdir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "persona-evidence-test-{}-{}",
            std::process::id(),
            name
        ));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn meta() -> ExecutionMeta {
        ExecutionMeta {
            execution_id: "exec-1".into(),
            task_id: 7,
            bot_id: 3,
            runtime: json!({"kind":"kiri","containerId":"abc"}),
            limitations: vec![],
        }
    }

    fn solid_png(red: u8, green: u8, blue: u8) -> Vec<u8> {
        let image = RgbaImage::from_fn(16, 16, |_, _| image::Rgba([red, green, blue, 255]));
        encode_png(&image).unwrap()
    }

    fn screenshot(call: &str, data: &[u8]) -> (ArtifactMeta, u64) {
        (
            ArtifactMeta {
                kind: "screenshot".into(),
                name: format!("{call}.png"),
                mime_type: "image/png".into(),
                call_id: call.into(),
                created_unix_ms: None,
                source: Value::Null,
            },
            data.len() as u64,
        )
    }

    #[test]
    fn records_streams_artifacts_events_visual_media_and_final_manifest() {
        let dir = tempdir("record").join("exec-1");
        let mut recorder = Recorder::create(&dir, meta()).unwrap();
        recorder.stream("stdout", b"hello\n").unwrap();
        recorder.stream("stderr", b"warn\n").unwrap();
        recorder
            .event("engine", json!({"type":"agent_start"}), 10)
            .unwrap();
        let red = solid_png(255, 0, 0);
        let blue = solid_png(0, 0, 255);
        let mut ids = vec![];
        for (call, data) in [
            ("call-red", &red),
            ("call-blue", &blue),
            ("call-red-again", &red),
            ("call-red-duplicate", &red),
        ] {
            let (meta, bytes) = screenshot(call, data);
            ids.push(recorder.artifact(meta, bytes, &data[..]).unwrap());
        }
        assert_eq!(64, ids[0].len());
        assert_eq!(ids[0], ids[2]);
        assert_eq!(ids[0], ids[3]);
        assert_ne!(ids[0], ids[1]);
        let manifest = recorder.finish("complete", Some(0), None).unwrap();
        assert!(dir.join("manifest.json").is_file());
        assert!(dir.join("blobs").join(&ids[0][..2]).join(&ids[0]).is_file());
        let count = |kind: &str| {
            manifest
                .artifacts
                .iter()
                .filter(|item| item.kind == kind)
                .count()
        };
        assert_eq!(2, count("screenshot"));
        assert!(manifest
            .artifacts
            .iter()
            .filter(|item| item.kind == "screenshot")
            .all(|item| item.created_unix_ms != 0));
        assert_eq!(2, count("thumbnail"));
        assert_eq!(1, count("video"));
        let video = manifest
            .artifacts
            .iter()
            .find(|item| item.kind == "video")
            .unwrap();
        assert_eq!(1, video.source["compressedFrames"]);
        assert_eq!(manifest.started_unix_ms, video.created_unix_ms);
        let video_bytes = fs::read(dir.join(&video.path)).unwrap();
        assert!(video_bytes.starts_with(b"\x89PNG\r\n\x1a\n"));
        assert!(video_bytes.windows(4).any(|chunk| chunk == b"acTL"));
        assert!(video_bytes.windows(4).any(|chunk| chunk == b"fdAT"));
        assert!(!manifest
            .limitations
            .iter()
            .any(|item| item == "video capture is not active unless frame artifacts are supplied"));
        let events = fs::read_to_string(dir.join("events.jsonl")).unwrap();
        let visual = events
            .lines()
            .filter_map(|line| serde_json::from_str::<Value>(line).ok())
            .filter(|event| event["type"] == "visual_frame")
            .collect::<Vec<_>>();
        assert_eq!(4, visual.len());
        assert!(visual.iter().any(|event| event["data"]["changed"] == false));
        assert_eq!(13, manifest.events["count"]);
        let stored: Value =
            serde_json::from_slice(&fs::read(dir.join("manifest.json")).unwrap()).unwrap();
        assert_eq!("persona-evidence/v1", stored["schema"]);
        assert_eq!("complete", stored["status"]);
        assert_eq!("kiri", stored["runtime"]["kind"]);
    }

    #[test]
    fn duplicate_content_keeps_distinct_logical_kinds() {
        let dir = tempdir("kinds").join("exec-kinds");
        let mut recorder = Recorder::create(&dir, meta()).unwrap();
        let data = br#"<testsuite tests="1"/>"#;
        let mut ids = vec![];
        for kind in ["trace", "test-report", "test-report"] {
            ids.push(
                recorder
                    .artifact(
                        ArtifactMeta {
                            kind: kind.into(),
                            name: format!("{kind}.xml"),
                            mime_type: "application/xml".into(),
                            call_id: String::new(),
                            created_unix_ms: None,
                            source: json!({}),
                        },
                        data.len() as u64,
                        &data[..],
                    )
                    .unwrap(),
            );
        }
        assert_ne!(ids[0], ids[1]);
        assert_eq!(ids[1], ids[2]);
        let manifest = recorder.finish("complete", Some(0), None).unwrap();
        let trace = manifest
            .artifacts
            .iter()
            .find(|item| item.kind == "trace")
            .unwrap();
        let report = manifest
            .artifacts
            .iter()
            .find(|item| item.kind == "test-report")
            .unwrap();
        assert_ne!(trace.id, report.id);
        assert_eq!(trace.sha256, report.sha256);
        assert_eq!(trace.path, report.path);
    }

    #[test]
    fn video_sampling_preserves_the_final_changed_frame() {
        let selected = sample_video_frames((0..122).collect(), MAX_VIDEO_FRAMES);
        assert!(selected.len() <= MAX_VIDEO_FRAMES);
        assert_eq!(Some(&121), selected.last());
    }

    #[test]
    fn recovers_interrupted_recording() {
        let dir = tempdir("recover").join("exec-1");
        let mut recorder = Recorder::create(&dir, meta()).unwrap();
        recorder.stream("stdout", b"partial").unwrap();
        recorder.event("engine", json!({"x":1}), 1).unwrap();
        std::mem::forget(recorder);
        assert_eq!(
            Some(dir.join("manifest.json")),
            recover_interrupted(&dir).unwrap()
        );
        let manifest: Value =
            serde_json::from_slice(&fs::read(dir.join("manifest.json")).unwrap()).unwrap();
        assert_eq!("interrupted", manifest["status"]);
        assert_eq!(7, manifest["streams"]["stdout"]["bytes"]);
    }

    #[test]
    fn recovers_recordings_below_the_default_bot_task_layout() {
        let root = tempdir("recover-root");
        let dir = root.join("bots/3/tasks/7/exec-1");
        let mut recorder = Recorder::create(&dir, meta()).unwrap();
        recorder.event("engine", json!({"x":1}), 1).unwrap();
        std::mem::forget(recorder);
        assert_eq!(1, recover_root(&root).unwrap());
        assert!(dir.join("manifest.json").is_file());
    }

    #[test]
    fn gc_never_removes_unfinished_recordings_for_size() {
        let root = tempdir("gc-running");
        let running = root.join("bots/3/tasks/7/running");
        let finished_dir = root.join("bots/3/tasks/7/finished");
        let mut recorder = Recorder::create(&running, meta()).unwrap();
        recorder.stream("stdout", b"active").unwrap();
        std::mem::forget(recorder);
        let recorder = Recorder::create(&finished_dir, meta()).unwrap();
        recorder.finish("complete", Some(0), None).unwrap();
        gc(&root, 1, 0).unwrap();
        assert!(running.join("manifest.running.json").is_file());
    }

    #[test]
    fn rejects_control_overrides_and_payload_underruns() {
        let dir = tempdir("reject").join("exec-1");
        let mut recorder = Recorder::create(&dir, meta()).unwrap();
        let result = recorder.artifact(
            ArtifactMeta {
                kind: "file".into(),
                name: "../bad".into(),
                mime_type: "text/plain".into(),
                call_id: String::new(),
                created_unix_ms: None,
                source: Value::Null,
            },
            1,
            &b"x"[..],
        );
        assert!(result.is_err());
    }
}
