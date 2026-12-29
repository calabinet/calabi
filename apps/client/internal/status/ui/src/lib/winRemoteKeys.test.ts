import { test } from "node:test";
import assert from "node:assert/strict";
import { keyHidPayload, systemActionPayload } from "./macRemote/protocol.ts";
import { WIN_MOD, WinKeyMapper, winHidCodes } from "./remote/winKeys.ts";

const ev = (m: { ctrl?: boolean; alt?: boolean; shift?: boolean; meta?: boolean; repeat?: boolean } = {}) => ({
  ctrlKey: !!m.ctrl,
  altKey: !!m.alt,
  shiftKey: !!m.shift,
  metaKey: !!m.meta,
  repeat: !!m.repeat,
  getModifierState: () => false,
});

test("keyHidPayload and systemActionPayload match Windows v2 wire layout", () => {
  const buf = keyHidPayload(winHidCodes.ArrowRight, true, WIN_MOD.ctrl | WIN_MOD.shift);
  assert.equal(buf.length, 8);
  assert.equal(buf[0], 6);
  const dv = new DataView(buf.buffer);
  assert.equal(dv.getUint16(1), 0x004f);
  assert.equal(buf[3], 1);
  assert.equal(dv.getUint32(4), WIN_MOD.ctrl | WIN_MOD.shift);

  const act = JSON.parse(new TextDecoder().decode(systemActionPayload("sas")));
  assert.deepEqual(act, { action: "sas" });
});

test("Windows 1:1 passthrough preserves HID usages and releases cleanly", () => {
  const m = new WinKeyMapper();
  const downCtrl = m.keyDown("ControlLeft", ev({ ctrl: true }), false);
  assert.deepEqual(downCtrl, [{ usage: 0xe0, down: true, modifiers: WIN_MOD.ctrl }]);

  const downC = m.keyDown("KeyC", ev({ ctrl: true }), false);
  assert.deepEqual(downC, [{ usage: 0x06, down: true, modifiers: WIN_MOD.ctrl }]);

  const upC = m.keyUp("KeyC", ev({ ctrl: true }), false);
  assert.deepEqual(upC, [{ usage: 0x06, down: false, modifiers: WIN_MOD.ctrl }]);

  const downWin = m.keyDown("MetaLeft", ev({ meta: true }), false);
  assert.deepEqual(downWin, [{ usage: 0xe3, down: true, modifiers: WIN_MOD.meta }]);

  const released = m.releaseAll().map(s => s.usage).sort((a, b) => a - b);
  assert.deepEqual(released, [0xe0, 0xe3]);
  assert.deepEqual(m.releaseAll(), []);
});

test("macOS -> Windows mapping translates Command to Ctrl and combo shortcuts cleanly", () => {
  const m = new WinKeyMapper();

  // ⌘+C -> Ctrl+C
  assert.deepEqual(m.keyDown("MetaLeft", ev({ meta: true }), true), [
    { usage: winHidCodes.ControlLeft, down: true, modifiers: WIN_MOD.ctrl },
  ]);
  assert.deepEqual(m.keyDown("KeyC", ev({ meta: true }), true), [
    { usage: winHidCodes.KeyC, down: true, modifiers: WIN_MOD.ctrl },
  ]);
  assert.deepEqual(m.keyUp("KeyC", ev({ meta: true }), true), [
    { usage: winHidCodes.KeyC, down: false, modifiers: WIN_MOD.ctrl },
  ]);

  // ⌘+⇧+Z -> Ctrl+Y (temporarily releases Shift so Windows sees Ctrl+Y, not Ctrl+Shift+Y)
  assert.deepEqual(m.keyDown("ShiftLeft", ev({ meta: true, shift: true }), true), [
    { usage: winHidCodes.ShiftLeft, down: true, modifiers: WIN_MOD.ctrl | WIN_MOD.shift },
  ]);
  const redoDown = m.keyDown("KeyZ", ev({ meta: true, shift: true }), true)!;
  assert.deepEqual(redoDown.map(s => [s.usage, s.down]), [
    [winHidCodes.ShiftLeft, false],
    [winHidCodes.KeyY, true],
  ]);
  const redoUp = m.keyUp("KeyZ", ev({ meta: true, shift: true }), true)!;
  assert.deepEqual(redoUp.map(s => [s.usage, s.down]), [
    [winHidCodes.KeyY, false],
    [winHidCodes.ShiftLeft, true],
  ]);
  m.keyUp("ShiftLeft", ev({ meta: true }), true);

  // ⌘+Q -> Alt+F4 (releases Ctrl, taps Alt+F4, restores Ctrl; ignores repeat)
  const quitDown = m.keyDown("KeyQ", ev({ meta: true }), true)!;
  assert.deepEqual(quitDown.map(s => [s.usage, s.down]), [
    [winHidCodes.ControlLeft, false],
    [winHidCodes.AltLeft, true],
    [winHidCodes.F4, true],
    [winHidCodes.F4, false],
    [winHidCodes.AltLeft, false],
    [winHidCodes.ControlLeft, true],
  ]);
  assert.deepEqual(m.keyDown("KeyQ", ev({ meta: true, repeat: true }), true), []);
  assert.deepEqual(m.keyUp("KeyQ", ev({ meta: true }), true), []);

  // ⌘+← -> Home (without Ctrl); ⌘+↑ -> Ctrl+Home (keeps Ctrl)
  const lineStartDown = m.keyDown("ArrowLeft", ev({ meta: true }), true)!;
  assert.deepEqual(lineStartDown.map(s => [s.usage, s.down]), [
    [winHidCodes.ControlLeft, false],
    [winHidCodes.Home, true],
  ]);
  const lineStartUp = m.keyUp("ArrowLeft", ev({ meta: true }), true)!;
  assert.deepEqual(lineStartUp.map(s => [s.usage, s.down]), [
    [winHidCodes.Home, false],
    [winHidCodes.ControlLeft, true],
  ]);
  const docTopDown = m.keyDown("ArrowUp", ev({ meta: true }), true)!;
  assert.deepEqual(docTopDown.map(s => [s.usage, s.down]), [
    [winHidCodes.Home, true],
  ]);
  m.keyUp("ArrowUp", ev({ meta: true }), true);
  m.keyUp("MetaLeft", ev(), true);

  // ⌥+ArrowRight -> Ctrl+ArrowRight (swaps Alt for Ctrl cleanly)
  m.keyDown("AltLeft", ev({ alt: true }), true);
  const wordRightDown = m.keyDown("ArrowRight", ev({ alt: true }), true)!;
  assert.deepEqual(wordRightDown.map(s => [s.usage, s.down]), [
    [winHidCodes.AltLeft, false],
    [winHidCodes.ControlLeft, true],
    [winHidCodes.ArrowRight, true],
  ]);
  const wordRightUp = m.keyUp("ArrowRight", ev({ alt: true }), true)!;
  assert.deepEqual(wordRightUp.map(s => [s.usage, s.down]), [
    [winHidCodes.ArrowRight, false],
    [winHidCodes.ControlLeft, false],
    [winHidCodes.AltLeft, true],
  ]);
  m.keyUp("AltLeft", ev(), true);

  // Zero stuck keys left held.
  assert.deepEqual(m.releaseAll(), []);
});
