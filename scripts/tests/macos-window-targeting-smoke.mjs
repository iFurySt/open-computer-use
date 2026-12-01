#!/usr/bin/env node
// Two disposable AppKit windows, native MCP, and the JavaScript adapter.
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as sleep } from 'node:timers/promises';
import { JsonLinePeer, createCuaApi } from '../node-repl/open-computer-use-repl.mjs';

if (!process.argv[2]) throw new Error('Pass an authorized, signed OCU executable');
const root = mkdtempSync(path.join(tmpdir(), 'ocu-window-binding-'));
const fixturePath = path.join(root, 'OCUWindowBindingFixture');
const exe = path.resolve(process.argv[2]);
const env = { ...process.env, OPEN_COMPUTER_USE_DISABLE_APP_AGENT_PROXY: '1', OPEN_COMPUTER_USE_VISUAL_CURSOR: '0', OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS: '0', OPEN_COMPUTER_USE_ACTION_READ_BACK: '1' };
const build = spawnSync('swiftc', [fileURLToPath(new URL('./fixtures/MacOSWindowTargetingFixture.swift', import.meta.url)), '-o', fixturePath], {encoding:'utf8'});
assert.equal(build.status, 0, build.stderr);
const fixture = spawn(fixturePath, [root], { stdio: 'ignore' });
const app = path.basename(fixturePath);
const peer = new JsonLinePeer({ command: exe, args: ['mcp'], env });
const state = () => JSON.parse(readFileSync(path.join(root, 'state.json'), 'utf8'));
const text = result => result.content.filter(x => x.type === 'text').map(x => x.text).join('\n');
const call = (name, args) => peer.request('tools/call', { name, arguments: { app, ...args } });
async function waitFor(predicate) {
  for (let i = 0; i < 140; i++) {
    try { if (predicate()) return; } catch {}
    await sleep(50);
  }
  assert.fail('Fixture condition timed out');
}
try {
  await waitFor(() => state().key === 'OCU Bind Alpha');
  const raw = spawnSync(exe, ['call', 'list_windows', '--args', JSON.stringify({app})], {env, encoding:'utf8'});
  assert.equal(raw.status, 0, raw.stderr || raw.stdout);
  assert.ok(JSON.parse(text(JSON.parse(raw.stdout))).windows.some(w => w.title === 'OCU Bind Bravo'));
  await peer.initialize();
  const cua = createCuaApi(peer, () => ({write() { }}));
  const receiver = await cua.getApp(app, {initialState:false});
  const windows = await receiver.listWindows();
  const bravo = windows.find(w => w.title === 'OCU Bind Bravo');
  assert.ok(bravo?.window_id > 0, JSON.stringify(windows));
  const initial = await receiver.getAXState({windowId:bravo.window_id, includeScreenshot:false, emit:false});
  assert.match(initial, /Window: "OCU Bind Bravo"/);
  assert.doesNotMatch(initial, /Alpha target/);
  for (const [name, args] of [['press_key', {key:'x'}], ['type_text', {text:'wrong window'}]]) {
    const denied = await call(name, args);
    assert.equal(denied.isError, true, text(denied));
    assert.match(text(denied), /does not hold keyboard focus|focused element belongs to another window/i);
  }
  assert.equal(state().a, 'alpha');
  assert.equal(state().b, 'bravo');
  const index = initial.match(/^\s*(\d+) button Bravo target/m)?.[1];
  assert.ok(index, initial);
  const clicked = await call('click', {element_index:index,click_method:'accessibility'});
  assert.ok(!clicked.isError, text(clicked));
  assert.match(text(clicked), /Window: "OCU Bind Bravo"/);
  await waitFor(() => state().clicksB === 1);
  assert.equal(state().clicksA, 0);
  writeFileSync(path.join(root, 'command'), 'close');
  await waitFor(() => !state().visibleB);
  await sleep(300);
  const closed = await call('press_key', {key:'x', key_method:'sky_key'});
  assert.equal(closed.isError, true, text(closed));
  assert.match(text(closed), /observed window changed or closed/);
  const reset = await receiver.getAXState({includeScreenshot:false, emit:false});
  assert.match(reset, /Window: "OCU Bind Alpha"/);
  console.log('PASS: CLI and JS window list, explicit MCP selection, wrong-focus keyboard refusal, exact AX click and read-back, closed-window refusal, reset');
} finally {
  peer.close();
  if (fixture.exitCode === null) fixture.kill('SIGTERM');
  await sleep(150);
  rmSync(root, {recursive:true,force:true});
}
