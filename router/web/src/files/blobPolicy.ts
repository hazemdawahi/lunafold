// Blob URL rules (auth.md §9): blob URLs only for images, audio, video and PDF with an explicit type; never
// navigate to or open a blob URL of HTML, SVG, XML or an unknown type (blob documents run in the page's origin).

const DISPLAY = /^(image\/(png|jpeg|gif|webp|avif|svg\+xml)|audio\/[a-z0-9.+-]+|video\/[a-z0-9.+-]+|application\/pdf)$/;
const OPENABLE = /^(image\/(png|jpeg|gif|webp|avif)|audio\/[a-z0-9.+-]+|video\/[a-z0-9.+-]+|application\/pdf)$/;

export class BlobPolicyError extends Error {
  constructor(type: string) {
    super(`Refusing a blob URL of type "${type}"`);
    this.name = "BlobPolicyError";
  }
}

/** For `<img>`, `<audio>`, `<video>` and the PDF "Open" button. SVG is allowed only for `<img>`. */
export function blobUrlFor(data: BlobPart | Blob, type: string): string {
  if (!DISPLAY.test(type)) throw new BlobPolicyError(type);
  const blob = data instanceof Blob && data.type === type ? data : new Blob([data], { type });
  return URL.createObjectURL(blob);
}

export function canNavigateTo(type: string): boolean {
  return OPENABLE.test(type);
}

/** Opens a blob URL in a new tab only for navigable types. */
export function openBlobUrl(url: string, type: string): void {
  if (!canNavigateTo(type) || !url.startsWith("blob:")) throw new BlobPolicyError(type);
  window.open(url, "_blank", "noopener");
}
