// Browser KeyboardEvent.code -> USB HID Usage Page 0x07 (aligned 1:1 with
// tools/win-remote-agent/src/logic.rs hid_usage_to_scancode) plus macOS -> Windows
// shortcut translation that manages physical modifier transitions for Windows SendInput.

import type { Mods } from "../macRemote/keys.ts";

export const winHidCodes: Record<string, number> = {
  // Letters A-Z (0x04..=0x1D)
  KeyA: 0x04, KeyB: 0x05, KeyC: 0x06, KeyD: 0x07, KeyE: 0x08, KeyF: 0x09, KeyG: 0x0a,
  KeyH: 0x0b, KeyI: 0x0c, KeyJ: 0x0d, KeyK: 0x0e, KeyL: 0x0f, KeyM: 0x10, KeyN: 0x11,
  KeyO: 0x12, KeyP: 0x13, KeyQ: 0x14, KeyR: 0x15, KeyS: 0x16, KeyT: 0x17, KeyU: 0x18,
  KeyV: 0x19, KeyW: 0x1a, KeyX: 0x1b, KeyY: 0x1c, KeyZ: 0x1d,

  // Digits 1-0 (0x1E..=0x27)
  Digit1: 0x1e, Digit2: 0x1f, Digit3: 0x20, Digit4: 0x21, Digit5: 0x22,
  Digit6: 0x23, Digit7: 0x24, Digit8: 0x25, Digit9: 0x26, Digit0: 0x27,

  // Control & punctuation (0x28..=0x39)
  Enter: 0x28, Escape: 0x29, Backspace: 0x2a, Tab: 0x2b, Space: 0x2c,
  Minus: 0x2d, Equal: 0x2e, BracketLeft: 0x2f, BracketRight: 0x30,
  Backslash: 0x31, IntlHash: 0x32, Semicolon: 0x33, Quote: 0x34, Backquote: 0x35,
  Comma: 0x36, Period: 0x37, Slash: 0x38, CapsLock: 0x39,

  // Function keys F1-F12 (0x3A..=0x45)
  F1: 0x3a, F2: 0x3b, F3: 0x3c, F4: 0x3d, F5: 0x3e, F6: 0x3f,
  F7: 0x40, F8: 0x41, F9: 0x42, F10: 0x43, F11: 0x44, F12: 0x45,

  // System / Navigation cluster (0x46..=0x52)
  PrintScreen: 0x46, ScrollLock: 0x47, Insert: 0x49, Home: 0x4a, PageUp: 0x4b,
  Delete: 0x4c, End: 0x4d, PageDown: 0x4e,
  ArrowRight: 0x4f, ArrowLeft: 0x50, ArrowDown: 0x51, ArrowUp: 0x52,

  // Numpad (0x53..=0x65)
  NumLock: 0x53, NumpadDivide: 0x54, NumpadMultiply: 0x55, NumpadSubtract: 0x56,
  NumpadAdd: 0x57, NumpadEnter: 0x58,
  Numpad1: 0x59, Numpad2: 0x5a, Numpad3: 0x5b, Numpad4: 0x5c, Numpad5: 0x5d,
  Numpad6: 0x5e, Numpad7: 0x5f, Numpad8: 0x60, Numpad9: 0x61, Numpad0: 0x62,
  NumpadDecimal: 0x63, IntlBackslash: 0x64, ContextMenu: 0x65,

  // F13-F24 (0x68..=0x73)
  F13: 0x68, F14: 0x69, F15: 0x6a, F16: 0x6b, F17: 0x6c, F18: 0x6d,
  F19: 0x6e, F20: 0x6f, F21: 0x70, F22: 0x71, F23: 0x72, F24: 0x73,

  // Modifiers (0xE0..=0xE7)
  ControlLeft: 0xe0, ShiftLeft: 0xe1, AltLeft: 0xe2, MetaLeft: 0xe3,
  ControlRight: 0xe4, ShiftRight: 0xe5, AltRight: 0xe6, MetaRight: 0xe7,
};

export const WIN_MOD = {
  ctrl: 1 << 0,
  shift: 1 << 1,
  alt: 1 << 2,
  meta: 1 << 3,
  caps: 1 << 4,
  num: 1 << 5,
} as const;

export interface WinKeyStep {
  usage: number;
  down: boolean;
  modifiers: number;
}

export type WinMods = Mods & { repeat?: boolean };

export function winModifiers(e: Mods, macAsCtrl: boolean): number {
  let m = 0;
  if (e.shiftKey) m |= WIN_MOD.shift;
  if (e.altKey) m |= WIN_MOD.alt;
  if (macAsCtrl) {
    if (e.ctrlKey || e.metaKey) m |= WIN_MOD.ctrl;
  } else {
    if (e.ctrlKey) m |= WIN_MOD.ctrl;
    if (e.metaKey) m |= WIN_MOD.meta;
  }
  if (e.getModifierState?.("CapsLock")) m |= WIN_MOD.caps;
  if (e.getModifierState?.("NumLock")) m |= WIN_MOD.num;
  return m;
}

const HID_LCTRL = winHidCodes.ControlLeft;
const HID_RCTRL = winHidCodes.ControlRight;
const HID_LSHIFT = winHidCodes.ShiftLeft;
const HID_RSHIFT = winHidCodes.ShiftRight;
const HID_LALT = winHidCodes.AltLeft;
const HID_RALT = winHidCodes.AltRight;

type ActiveKey =
  | { kind: "simple"; usage: number }
  | { kind: "oneshot" }
  | { kind: "swap"; usage: number; released: number[]; pressed: number[] };

/**
 * Translates browser keyboard events into ordered Windows HID key steps, tracking
 * currently held remote usages so combo remaps (Mac -> Windows) and blur/disconnect
 * never leave stuck Ctrl/Alt/Shift modifiers on the Windows host.
 */
export class WinKeyMapper {
  private active = new Map<string, ActiveKey>();
  private remoteHeld = new Set<number>();

  keyDown(code: string, e: WinMods, macAsCtrl: boolean): WinKeyStep[] | null {
    const base = winHidCodes[code];
    if (base === undefined) return null;

    const mods = winModifiers(e, macAsCtrl);
    const steps: WinKeyStep[] = [];
    const emit = (usage: number, down: boolean, m = mods) => {
      if (down) {
        this.remoteHeld.add(usage);
      } else {
        this.remoteHeld.delete(usage);
      }
      steps.push({ usage, down, modifiers: m });
    };
    const releaseIfHeld = (candidates: number[]): number[] => {
      const released: number[] = [];
      for (const u of candidates) {
        if (this.remoteHeld.has(u)) {
          emit(u, false);
          released.push(u);
        }
      }
      return released;
    };

    if (!macAsCtrl) {
      this.active.set(code, { kind: "simple", usage: base });
      emit(base, true);
      return steps;
    }

    // 1. Command acts as Ctrl on Windows (⌘+C/V/X/A/Z/S/F/P/W/T/R work naturally).
    if (code === "MetaLeft") {
      this.active.set(code, { kind: "simple", usage: HID_LCTRL });
      emit(HID_LCTRL, true);
      return steps;
    }
    if (code === "MetaRight") {
      this.active.set(code, { kind: "simple", usage: HID_RCTRL });
      emit(HID_RCTRL, true);
      return steps;
    }

    // 2. ⌘+Q -> Alt+F4 (one-shot, ignores key repeat).
    if (code === "KeyQ" && e.metaKey && !e.altKey && !e.shiftKey) {
      this.active.set(code, { kind: "oneshot" });
      if (e.repeat) return steps;
      const releasedCtrl = releaseIfHeld([HID_LCTRL, HID_RCTRL]);
      const altMod = (mods & ~WIN_MOD.ctrl) | WIN_MOD.alt;
      emit(HID_LALT, true, altMod);
      emit(winHidCodes.F4, true, altMod);
      emit(winHidCodes.F4, false, altMod);
      emit(HID_LALT, false, mods & ~WIN_MOD.ctrl);
      for (const u of releasedCtrl) emit(u, true, mods);
      return steps;
    }

    // 3. ⌘+⇧+Z -> Ctrl+Y (Redo).
    if (code === "KeyZ" && e.metaKey && e.shiftKey && !e.altKey) {
      const prev = this.active.get(code);
      if (prev?.kind === "swap") {
        emit(prev.usage, true, mods & ~WIN_MOD.shift);
        return steps;
      }
      const released = releaseIfHeld([HID_LSHIFT, HID_RSHIFT]);
      const usage = winHidCodes.KeyY;
      this.active.set(code, { kind: "swap", usage, released, pressed: [] });
      emit(usage, true, mods & ~WIN_MOD.shift);
      return steps;
    }

    // 4. ⌘+← / ⌘+→ -> Home / End (line start/end without Ctrl).
    if ((code === "ArrowLeft" || code === "ArrowRight") && e.metaKey && !e.altKey) {
      const prev = this.active.get(code);
      if (prev?.kind === "swap") {
        emit(prev.usage, true, mods & ~WIN_MOD.ctrl);
        return steps;
      }
      const released = releaseIfHeld([HID_LCTRL, HID_RCTRL]);
      const usage = code === "ArrowLeft" ? winHidCodes.Home : winHidCodes.End;
      this.active.set(code, { kind: "swap", usage, released, pressed: [] });
      emit(usage, true, mods & ~WIN_MOD.ctrl);
      return steps;
    }

    // 5. ⌘+↑ / ⌘+↓ -> Ctrl+Home / Ctrl+End (document start/end; Ctrl is already held via ⌘).
    if ((code === "ArrowUp" || code === "ArrowDown") && e.metaKey && !e.altKey) {
      const usage = code === "ArrowUp" ? winHidCodes.Home : winHidCodes.End;
      this.active.set(code, { kind: "simple", usage });
      emit(usage, true);
      return steps;
    }

    // 6. ⌥ + ArrowLeft / ArrowRight / Backspace / Delete -> Ctrl + same key (word navigation/delete).
    if (
      (code === "ArrowLeft" || code === "ArrowRight" || code === "Backspace" || code === "Delete") &&
      e.altKey && !e.metaKey && !e.ctrlKey
    ) {
      const prev = this.active.get(code);
      if (prev?.kind === "swap") {
        emit(prev.usage, true, (mods & ~WIN_MOD.alt) | WIN_MOD.ctrl);
        return steps;
      }
      const released = releaseIfHeld([HID_LALT, HID_RALT]);
      const pressed: number[] = [];
      const ctrlMod = (mods & ~WIN_MOD.alt) | WIN_MOD.ctrl;
      if (!this.remoteHeld.has(HID_LCTRL) && !this.remoteHeld.has(HID_RCTRL)) {
        emit(HID_LCTRL, true, ctrlMod);
        pressed.push(HID_LCTRL);
      }
      this.active.set(code, { kind: "swap", usage: base, released, pressed });
      emit(base, true, ctrlMod);
      return steps;
    }

    // Default passthrough.
    this.active.set(code, { kind: "simple", usage: base });
    emit(base, true);
    return steps;
  }

  keyUp(code: string, e: WinMods, macAsCtrl: boolean): WinKeyStep[] | null {
    const entry = this.active.get(code);
    if (!entry) {
      return winHidCodes[code] !== undefined ? [] : null;
    }
    this.active.delete(code);

    const mods = winModifiers(e, macAsCtrl);
    const steps: WinKeyStep[] = [];
    const emit = (usage: number, down: boolean, m = mods) => {
      if (down) {
        this.remoteHeld.add(usage);
      } else {
        this.remoteHeld.delete(usage);
      }
      steps.push({ usage, down, modifiers: m });
    };

    if (entry.kind === "oneshot") {
      return steps;
    }
    if (entry.kind === "simple") {
      emit(entry.usage, false);
      return steps;
    }

    // Swap entry: release remapped key, release synthetic modifiers, restore temporarily released modifiers if still physically held.
    emit(entry.usage, false);
    for (const u of entry.pressed) {
      if (this.remoteHeld.has(u)) emit(u, false);
    }
    for (const u of entry.released) {
      const stillHeld =
        ((u === HID_LCTRL || u === HID_RCTRL) && (e.ctrlKey || (macAsCtrl && e.metaKey))) ||
        ((u === HID_LSHIFT || u === HID_RSHIFT) && e.shiftKey) ||
        ((u === HID_LALT || u === HID_RALT) && e.altKey);
      if (stillHeld && !this.remoteHeld.has(u)) {
        emit(u, true);
      }
    }
    return steps;
  }

  releaseAll(): WinKeyStep[] {
    const steps: WinKeyStep[] = [];
    for (const usage of this.remoteHeld) {
      steps.push({ usage, down: false, modifiers: 0 });
    }
    this.remoteHeld.clear();
    this.active.clear();
    return steps;
  }
}
