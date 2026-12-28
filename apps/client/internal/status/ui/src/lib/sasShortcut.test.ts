import { test } from "node:test";
import assert from "node:assert/strict";
import { isSasShortcut } from "./macRemote/sasShortcut.ts";

const key = (code: string, mods: Partial<Record<"ctrlKey" | "shiftKey" | "altKey" | "metaKey", boolean>>) =>
  ({ code, ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, ...mods });

test("Ctrl+Shift+Del stands for Ctrl+Alt+Del", () => {
  assert.equal(isSasShortcut(key("Delete", { ctrlKey: true, shiftKey: true }), false), true);
  assert.equal(isSasShortcut(key("Backspace", { ctrlKey: true, shiftKey: true }), false), false);
  assert.equal(isSasShortcut(key("Backspace", { ctrlKey: true, shiftKey: true }), true), true);
  assert.equal(isSasShortcut(key("Backspace", { metaKey: true, shiftKey: true }), true), true);
  assert.equal(isSasShortcut(key("Delete", { ctrlKey: true }), false), false);
  assert.equal(isSasShortcut(key("Delete", { ctrlKey: true, shiftKey: true, altKey: true }), false), false);
});

test("Ctrl+Alt+Del itself counts where it reaches the page", () => {
  assert.equal(isSasShortcut(key("Delete", { ctrlKey: true, altKey: true }), false), true);
  assert.equal(isSasShortcut(key("Backspace", { ctrlKey: true, altKey: true }), true), true);
  assert.equal(isSasShortcut(key("Backspace", { metaKey: true, altKey: true }), true), false);
});
