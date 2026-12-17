import { renderUnicodeCompact } from "uqr";

/** A QR code drawn with half blocks, with a quiet zone so phone cameras find it on dark terminals too. */
export const renderQr = (text: string): string => renderUnicodeCompact(text, { ecc: "M", border: 2 });
