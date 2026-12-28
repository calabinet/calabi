// A Windows controller's keys do on the Mac what they do on Windows; a Mac's go as they are.
import { test } from "node:test";
import assert from "node:assert/strict";
import { translateKey, keyUp, FLAG, FILE_KEY, macKeyCodes as K } from "./macRemote/keys.ts";

const ev = (m: { ctrl?: boolean; alt?: boolean; shift?: boolean; meta?: boolean } = {}) => ({
  ctrlKey: !!m.ctrl, altKey: !!m.alt, shiftKey: !!m.shift, metaKey: !!m.meta, getModifierState: () => false,
});
const win = (code: string, m = {}) => translateKey(code, ev(m), true);
const { command: CMD, option: OPT, shift: SHIFT } = FLAG;

test("Windows editing keys become the Mac keys that do the same", () => {
  const cases: [string, Record<string, boolean>, number, number][] = [
    ["KeyC", { ctrl: true }, K.KeyC, CMD],
    ["KeyY", { ctrl: true }, K.KeyZ, CMD | SHIFT],
    ["Delete", { ctrl: true }, K.Delete, OPT],
    ["Delete", { ctrl: true, shift: true }, K.Delete, OPT | SHIFT],
    ["Backspace", { ctrl: true }, K.Backspace, OPT],
    ["Backspace", {}, K.Backspace, 0],
    ["Home", {}, K.ArrowLeft, CMD],
    ["End", { shift: true }, K.ArrowRight, CMD | SHIFT],
    ["Home", { ctrl: true }, K.ArrowUp, CMD],
    ["End", { ctrl: true, shift: true }, K.ArrowDown, CMD | SHIFT],
    ["ArrowLeft", { ctrl: true }, K.ArrowLeft, OPT],
    ["ArrowRight", { ctrl: true, shift: true }, K.ArrowRight, OPT | SHIFT],
    ["ArrowDown", { ctrl: true }, K.ArrowDown, OPT],
    ["ArrowLeft", {}, K.ArrowLeft, 0],
    ["F4", { alt: true }, K.KeyW, CMD],
    ["ControlLeft", { ctrl: true }, K.MetaLeft, CMD],
  ];
  for (const [code, m, want, flags] of cases) assert.deepEqual(win(code, m), { code: want, flags }, `${code} ${JSON.stringify(m)}`);
});

test("file-manager keys are marked for Finder, with their ordinary meaning kept", () => {
  assert.deepEqual(win("Delete"), { code: K.Delete, flags: FILE_KEY });
  assert.deepEqual(win("Delete", { shift: true }), { code: K.Delete, flags: SHIFT + FILE_KEY });
  assert.deepEqual(win("Enter"), { code: K.Enter, flags: FILE_KEY });
  assert.deepEqual(win("NumpadEnter"), { code: K.Enter, flags: FILE_KEY });
  assert.deepEqual(win("Enter", { alt: true }), { code: K.Enter, flags: OPT + FILE_KEY });
  assert.deepEqual(win("F2"), { code: K.F2, flags: FILE_KEY });
  assert.deepEqual(win("F2", { shift: true }), { code: K.F2, flags: SHIFT }, "only a plain F2 renames");
  assert.deepEqual(win("Enter", { ctrl: true }), { code: K.Enter, flags: CMD });
});

test("a Mac controller's keys go as they are", () => {
  for (const [code, m] of [["Delete", {}], ["Home", {}], ["KeyY", { meta: true }], ["Backspace", { alt: true }], ["Enter", {}], ["F2", {}]] as const) {
    const got = translateKey(code, ev(m), false)!;
    assert.equal(got.code, K[code], code);
    assert.equal(got.flags >= FILE_KEY, false, `${code} is not marked`);
  }
  assert.deepEqual(translateKey("Home", ev(), false), { code: K.Home, flags: 0 });
  assert.deepEqual(translateKey("ControlLeft", ev({ ctrl: true }), false), { code: K.ControlLeft, flags: FLAG.control });
  assert.equal(translateKey("Unidentified", ev(), true), undefined);
});

test("a key goes up with the modifiers held then, not those of when it went down", () => {
  // Ctrl down is ⌘ down; Ctrl up must say ⌘ is no longer held.
  const ctrl = win("ControlLeft", { ctrl: true })!;
  assert.deepEqual(keyUp(ctrl, ev(), true), { code: K.MetaLeft, flags: 0 });
  const shift = translateKey("ShiftLeft", ev({ shift: true }), false)!;
  assert.deepEqual(keyUp(shift, ev(), false), { code: K.ShiftLeft, flags: 0 });
  // A translated key goes up as what it went down as, without the Finder mark.
  const home = win("Home", { shift: true })!;
  assert.deepEqual(keyUp(home, ev({ shift: true }), true), { code: K.ArrowLeft, flags: SHIFT });
  const del = win("Delete")!;
  assert.deepEqual(keyUp(del, ev(), true), { code: K.Delete, flags: 0 });
});

test("with Ctrl as Command every Ctrl combination is a Command one; Insert pairs copy and paste", () => {
  assert.deepEqual(win("Tab", { ctrl: true }), { code: K.Tab, flags: CMD });
  assert.deepEqual(win("Space", { ctrl: true }), { code: K.Space, flags: CMD });
  assert.deepEqual(win("Insert", { ctrl: true }), { code: K.KeyC, flags: CMD });
  assert.deepEqual(win("Insert", { shift: true }), { code: K.KeyV, flags: CMD });
});

test("without it Ctrl is Control, the Windows key is Command and nothing is translated", () => {
  const raw = (code: string, m = {}) => translateKey(code, ev(m), false);
  assert.deepEqual(raw("Space", { ctrl: true }), { code: K.Space, flags: FLAG.control });
  assert.deepEqual(raw("Tab", { ctrl: true }), { code: K.Tab, flags: FLAG.control });
  assert.deepEqual(raw("ControlLeft", { ctrl: true }), { code: K.ControlLeft, flags: FLAG.control });
  assert.deepEqual(raw("MetaLeft", { meta: true }), { code: K.MetaLeft, flags: CMD });
  assert.deepEqual(raw("Home"), { code: K.Home, flags: 0 });
});
