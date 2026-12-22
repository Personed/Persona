import type { Attachment } from "@persona/agent/attachments";
import { Button } from "@persona/ui/controls";
import { PanelDialog } from "@persona/ui/dialog";
import { ScrollArea } from "@persona/ui/scroll-area";
import { ArrowClockwiseIcon } from "@phosphor-icons/react/dist/csr/ArrowClockwise";
import { CaretLeftIcon } from "@phosphor-icons/react/dist/csr/CaretLeft";
import { CaretRightIcon } from "@phosphor-icons/react/dist/csr/CaretRight";
import { DownloadSimpleIcon } from "@phosphor-icons/react/dist/csr/DownloadSimple";
import { MagnifyingGlassPlusIcon } from "@phosphor-icons/react/dist/csr/MagnifyingGlassPlus";
import { XIcon } from "@phosphor-icons/react/dist/csr/X";
import { type CSSProperties, useEffect, useRef, useState } from "react";
import { chatCopy } from "./copy.ts";
export function ImageGallery({
  botId,
  files,
  onDownload,
  downloading,
  error,
  caption,
}: {
  botId: number;
  files: Attachment[];
  onDownload: (file: Attachment) => void;
  downloading: boolean;
  error?: string;
  caption?: string;
}) {
  const [selected, setSelected] = useState<number | null>(null);
  const [failed, setFailed] = useState<Set<string>>(() => new Set());
  const trigger = useRef<HTMLButtonElement>(null);
  const file = selected === null ? undefined : files[selected];
  const [rotation, setRotation] = useState(0);
  const [zoomed, setZoomed] = useState(false);
  const activeThumbnail = useRef<HTMLButtonElement>(null);
  function select(index: number) {
    setSelected(index);
    setRotation(0);
    setZoomed(false);
  }
  function move(offset: number) {
    select(((selected ?? 0) + offset + files.length) % files.length);
  }
  useEffect(() => {
    if (selected === null) return;
    activeThumbnail.current?.scrollIntoView({
      block: "nearest",
      inline: "center",
    });
  }, [selected]);
  useEffect(() => {
    if (!file || files.length < 2) return;
    const navigate = (event: KeyboardEvent) => {
      if (
        (event.key !== "ArrowLeft" && event.key !== "ArrowRight") ||
        !(event.target instanceof Element) ||
        event.target.closest(".image-viewer") === null
      )
        return;
      event.preventDefault();
      setSelected(
        (current) =>
          ((current ?? 0) +
            (event.key === "ArrowRight" ? 1 : -1) +
            files.length) %
          files.length,
      );
      setRotation(0);
      setZoomed(false);
    };
    // React can drop synthetic key events while a View Transition commits.
    window.addEventListener("keydown", navigate, true);
    return () => window.removeEventListener("keydown", navigate, true);
  }, [file, files.length]);
  const alert = error && (
    <p role="alert" className="alert">
      {error}
    </p>
  );
  function image(file: Attachment, lazy: boolean) {
    return failed.has(file.id) ? (
      <span className="image-unavailable">{chatCopy.imageUnavailable}</span>
    ) : (
      <img
        src={`/files/${botId}/${file.id}`}
        alt={file.name}
        loading={lazy ? "lazy" : "eager"}
        onError={() => setFailed((current) => new Set(current).add(file.id))}
      />
    );
  }
  return (
    <>
      <fieldset
        className="image-gallery"
        aria-label={chatCopy.gallery}
        data-count={files.length}
      >
        {files.map((item, index) => (
          <button
            key={item.id}
            type="button"
            className="image-thumbnail"
            aria-label={`${chatCopy.viewImage} ${item.name}`}
            onClick={(event) => {
              trigger.current = event.currentTarget;
              select(index);
            }}
          >
            {image(item, true)}
          </button>
        ))}
      </fieldset>
      {!file && alert}
      <PanelDialog.Root
        open={Boolean(file)}
        onOpenChange={(open) => {
          if (!open) setSelected(null);
        }}
      >
        <PanelDialog.Portal>
          <PanelDialog.Backdrop className="image-viewer-backdrop" />
          <PanelDialog.Popup
            className="image-viewer"
            finalFocus={() => trigger.current}
          >
            {file && (
              <>
                <header className="image-viewer-header">
                  <div className="image-viewer-info">
                    <PanelDialog.Title>{file.name}</PanelDialog.Title>
                    <span aria-live="polite">
                      {(selected ?? 0) + 1} / {files.length}
                    </span>
                  </div>
                  <div className="image-viewer-toolbar">
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`${chatCopy.download} ${file.name}`}
                      title={chatCopy.download}
                      disabled={downloading}
                      onClick={() => onDownload(file)}
                    >
                      <DownloadSimpleIcon />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={chatCopy.rotateImage}
                      title={chatCopy.rotateImage}
                      disabled={failed.has(file.id)}
                      onClick={() => setRotation((angle) => (angle + 90) % 360)}
                    >
                      <ArrowClockwiseIcon />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={chatCopy.zoomImage}
                      aria-pressed={zoomed}
                      title={zoomed ? chatCopy.fitWindow : chatCopy.zoomImage}
                      disabled={failed.has(file.id)}
                      onClick={() => setZoomed((value) => !value)}
                    >
                      <MagnifyingGlassPlusIcon />
                    </Button>
                    <PanelDialog.Close
                      aria-label={chatCopy.closeDialog}
                      title={chatCopy.close}
                      render={<Button variant="ghost" size="icon" />}
                    >
                      <XIcon />
                    </PanelDialog.Close>
                  </div>
                </header>
                <div className="image-viewer-main">
                  {files.length > 1 && (
                    <Button
                      variant="ghost"
                      size="icon"
                      className="image-viewer-previous"
                      aria-label={chatCopy.previousImage}
                      onClick={() => move(-1)}
                    >
                      <CaretLeftIcon />
                    </Button>
                  )}
                  <div className="image-viewer-stage" key={file.id}>
                    <div
                      className="image-viewer-canvas"
                      data-zoomed={zoomed}
                      data-turned={rotation % 180 !== 0}
                      style={
                        {
                          "--image-rotation": `${rotation}deg`,
                        } as CSSProperties
                      }
                    >
                      {image(file, false)}
                    </div>
                  </div>
                  {files.length > 1 && (
                    <Button
                      variant="ghost"
                      size="icon"
                      className="image-viewer-next"
                      aria-label={chatCopy.nextImage}
                      onClick={() => move(1)}
                    >
                      <CaretRightIcon />
                    </Button>
                  )}
                </div>
                <footer className="image-viewer-footer">
                  {caption && <p className="image-viewer-caption">{caption}</p>}
                  {file.source?.capturedAt &&
                    !Number.isNaN(Date.parse(file.source.capturedAt)) && (
                      <p className="image-details">
                        <time dateTime={file.source.capturedAt}>
                          {new Date(file.source.capturedAt).toLocaleString()}
                        </time>
                        {file.source.url && (
                          <>
                            {" "}
                            ·{" "}
                            <a
                              href={file.source.url}
                              target="_blank"
                              rel="noreferrer"
                            >
                              {chatCopy.imageSource}
                            </a>
                          </>
                        )}
                      </p>
                    )}
                  {alert}
                  {files.length > 1 && (
                    <ScrollArea
                      className="image-viewer-strip"
                      orientation="horizontal"
                    >
                      <nav
                        className="image-viewer-thumbnails"
                        aria-label={chatCopy.imageThumbnails}
                      >
                        {files.map((item, index) => (
                          <button
                            type="button"
                            key={item.id}
                            ref={
                              index === selected ? activeThumbnail : undefined
                            }
                            aria-label={`${chatCopy.viewImage} ${item.name}`}
                            aria-current={
                              index === selected ? "true" : undefined
                            }
                            onClick={() => select(index)}
                          >
                            <img
                              src={`/files/${botId}/${item.id}`}
                              alt=""
                              loading="lazy"
                            />
                          </button>
                        ))}
                      </nav>
                    </ScrollArea>
                  )}
                </footer>
              </>
            )}
          </PanelDialog.Popup>
        </PanelDialog.Portal>
      </PanelDialog.Root>
    </>
  );
}
