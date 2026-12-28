// Clipboard text between the controller and the Mac.

/** The most UTF-8 bytes either side sends, the same as the daemon's ClipboardLimit. */
export const CLIPBOARD_LIMIT = 1 << 20;

/** Text as the Mac keeps it: line breaks are LF. */
export const toMacText = (text: string) => text.replace(/\r\n?/g, "\n");

/** Text for this computer's clipboard: Windows wants CRLF line breaks. */
export const toLocalText = (text: string, windows: boolean) => (windows ? toMacText(text).replace(/\n/g, "\r\n") : text);
