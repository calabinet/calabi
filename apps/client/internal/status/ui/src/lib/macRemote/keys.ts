// Browser key events to macOS virtual key codes (the ANSI layout) and CGEventFlags.

export const macKeyCodes: Record<string, number> = {
  KeyA: 0, KeyS: 1, KeyD: 2, KeyF: 3, KeyH: 4, KeyG: 5, KeyZ: 6, KeyX: 7, KeyC: 8, KeyV: 9, KeyB: 11,
  KeyQ: 12, KeyW: 13, KeyE: 14, KeyR: 15, KeyY: 16, KeyT: 17,
  Digit1: 18, Digit2: 19, Digit3: 20, Digit4: 21, Digit6: 22, Digit5: 23, Equal: 24, Digit9: 25, Digit7: 26,
  Minus: 27, Digit8: 28, Digit0: 29, BracketRight: 30, KeyO: 31, KeyU: 32, BracketLeft: 33, KeyI: 34, KeyP: 35,
  Enter: 36, KeyL: 37, KeyJ: 38, Quote: 39, KeyK: 40, Semicolon: 41, Backslash: 42, Comma: 43, Slash: 44,
  KeyN: 45, KeyM: 46, Period: 47, Tab: 48, Space: 49, Backquote: 50, Backspace: 51, Escape: 53,
  MetaRight: 54, MetaLeft: 55, ShiftLeft: 56, CapsLock: 57, AltLeft: 58, ControlLeft: 59,
  ShiftRight: 60, AltRight: 61, ControlRight: 62,
  NumpadDecimal: 65, NumpadMultiply: 67, NumpadAdd: 69, NumpadDivide: 75, NumpadEnter: 76,
  NumpadSubtract: 78, NumpadEqual: 81,
  Numpad0: 82, Numpad1: 83, Numpad2: 84, Numpad3: 85, Numpad4: 86, Numpad5: 87, Numpad6: 88, Numpad7: 89,
  Numpad8: 91, Numpad9: 92,
  F5: 96, F6: 97, F7: 98, F3: 99, F8: 100, F9: 101, F11: 103, F10: 109, F12: 111, F4: 118, F2: 120, F1: 122,
  Home: 115, PageUp: 116, Delete: 117, End: 119, PageDown: 121,
  ArrowLeft: 123, ArrowRight: 124, ArrowDown: 125, ArrowUp: 126,
  IntlBackslash: 10, Insert: 114,
};

// CGEventFlags
export const FLAG = { caps: 0x10000, shift: 0x20000, control: 0x40000, option: 0x80000, command: 0x100000 } as const;

/**
 * Not a CGEventFlag: a Windows file-manager key (Delete, Shift+Delete, Enter, Alt+Enter, F2). The Mac
 * turns it into Finder's command when Finder is in front and nothing is being typed, and drops the
 * bit otherwise.
 */
export const FILE_KEY = 2 ** 40;

export interface KeyOptions {
  /** Windows controllers: Ctrl does what Command does on a Mac (copy, paste, select all …). */
  ctrlAsCommand: boolean;
}

/** The Mac key code for a browser key, or undefined when there is none. */
export function macKey(code: string, opts: KeyOptions): number | undefined {
  if (opts.ctrlAsCommand) {
    if (code === "ControlLeft") return macKeyCodes.MetaLeft;
    if (code === "ControlRight") return macKeyCodes.MetaRight;
    // The Windows key is then free to be Option's neighbour: the Mac's Control.
    if (code === "MetaLeft") return macKeyCodes.ControlLeft;
    if (code === "MetaRight") return macKeyCodes.ControlRight;
  }
  return macKeyCodes[code];
}

export type Mods = Pick<KeyboardEvent, "shiftKey" | "ctrlKey" | "altKey" | "metaKey" | "getModifierState">;

export function macFlags(e: Mods, opts: KeyOptions): number {
  let f = 0;
  if (e.shiftKey) f |= FLAG.shift;
  if (e.altKey) f |= FLAG.option;
  if (opts.ctrlAsCommand) {
    if (e.ctrlKey) f |= FLAG.command;
    if (e.metaKey) f |= FLAG.control;
  } else {
    if (e.ctrlKey) f |= FLAG.control;
    if (e.metaKey) f |= FLAG.command;
  }
  if (e.getModifierState && e.getModifierState("CapsLock")) f |= FLAG.caps;
  return f;
}

/** Keys that produce text through an input method rather than a key code (Chinese, Japanese …). */
export const isPrintableText = (key: string) => key.length > 0 && [...key].length === 1 && key >= " " && key !== "\x7f";

const K = macKeyCodes;

/**
 * One key of the controller as the Mac gets it. A Mac controller's keys go as they are; a Windows
 * controller's do what they do on Windows: Ctrl is ⌘ for shortcuts, and the editing keys
 * become the Mac keys that do the same thing. Undefined when the key has no Mac counterpart.
 */
export function translateKey(code: string, e: Mods, windows: boolean): { code: number; flags: number } | undefined {
  const mac = macKey(code, { ctrlAsCommand: windows });
  if (mac === undefined) return undefined;
  const flags = macFlags(e, { ctrlAsCommand: windows });
  if (!windows) return { code: mac, flags };
  // Without the ⌘ that Ctrl turned into.
  const rest = flags - (flags & FLAG.command);
  const ctrl = e.ctrlKey, alt = e.altKey, shift = e.shiftKey;
  switch (code) {
    case "Insert":   // Ctrl+Insert copies and Shift+Insert pastes
      if (ctrl && !shift && !alt) return { code: K.KeyC, flags: rest | FLAG.command };
      if (shift && !ctrl && !alt) return { code: K.KeyV, flags: (rest & ~FLAG.shift) | FLAG.command };
      break;
    case "KeyY": if (ctrl && !shift && !alt) return { code: K.KeyZ, flags: rest | FLAG.command | FLAG.shift }; break;
    case "Delete":
      if (ctrl && !alt) return { code: K.Delete, flags: rest | FLAG.option };   // the next word
      if (!ctrl && !alt) return { code: K.Delete, flags: flags + FILE_KEY };     // Finder: to the Bin
      break;
    case "Backspace": if (ctrl && !alt) return { code: K.Backspace, flags: rest | FLAG.option }; break;
    case "Home": return { code: ctrl ? K.ArrowUp : K.ArrowLeft, flags: rest | FLAG.command };
    case "End": return { code: ctrl ? K.ArrowDown : K.ArrowRight, flags: rest | FLAG.command };
    case "ArrowLeft": case "ArrowRight": case "ArrowUp": case "ArrowDown":
      if (ctrl) return { code: mac, flags: rest | FLAG.option };                 // by word / paragraph
      break;
    case "Enter": case "NumpadEnter":
      if (!ctrl) return { code: K.Enter, flags: flags + FILE_KEY };              // Finder: open, Alt: info
      break;
    case "F2": if (!ctrl && !alt && !shift) return { code: mac, flags: flags + FILE_KEY }; break;  // Finder: rename
    case "F4": if (alt && !ctrl) return { code: K.KeyW, flags: FLAG.command }; break;                // close the window
  }
  return { code: mac, flags };
}

/**
 * A key going up: the Mac key it went down as (whatever was let go of in between), with the
 * modifiers as they are now. Sending those of the moment it went down would leave a modifier held
 * on the Mac after it is let go (Ctrl up still saying ⌘, so a click selects more files).
 */
export function keyUp(down: { code: number }, e: Mods, windows: boolean): { code: number; flags: number } {
  return { code: down.code, flags: macFlags(e, { ctrlAsCommand: windows }) };
}
