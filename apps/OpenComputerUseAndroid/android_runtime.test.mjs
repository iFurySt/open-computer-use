import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  createFramedChannel,
  createPersistentShell,
  parseAndroidTree,
  renderAndroidTree,
  settleSignature,
} from "./bridge.mjs";
import { createAndroidMcpHandler, ANDROID_TOOLS } from "./mcp.mjs";

test("createFramedChannel handles split chunks, binary payloads, and ERR replies", async () => {
  const proc = spawn(process.execPath, [
    "-e",
    `
    process.stdout.write("OK 5\\nready");
    process.stdin.on("data", (d) => {
      for (const line of d.toString().split("\\n").filter(Boolean)) {
        if (line === "ping") process.stdout.write("OK 4\\npong");
        else if (line === "bin") {
          const buf = Buffer.from([0xff, 0xd8, 0x00, 0x01, 0xff, 0xd9]);
          process.stdout.write("OK " + buf.length + "\\n");
          process.stdout.write(buf);
        } else if (line === "bad") process.stdout.write("ERR boom\\n");
        else if (line === "quit") process.exit(0);
      }
    });
    `,
  ]);
  const chan = createFramedChannel(proc);
  assert.equal((await chan.send(null)).toString("utf8"), "ready");
  assert.equal((await chan.send("ping")).toString("utf8"), "pong");
  const bin = await chan.send("bin");
  assert.deepEqual([...bin], [0xff, 0xd8, 0x00, 0x01, 0xff, 0xd9]);
  await assert.rejects(() => chan.send("bad"), /boom/);
  proc.kill();
});

test("createPersistentShell runs commands sequentially with exit codes", async () => {
  const proc = spawn("/bin/sh", [], { stdio: ["pipe", "pipe", "ignore"] });
  const sh = createPersistentShell(proc);
  const r1 = await sh.run("printf 'hello-android'");
  assert.equal(r1.code, 0);
  assert.equal(r1.text, "hello-android");
  const r2 = await sh.run("false");
  assert.equal(r2.code, 1);
  sh.close();
});

test("parseAndroidTree & settleSignature parse interactive XML and normalize clocks", () => {
  const xml = `
    <hierarchy>
      <node class="android.widget.TextView" text="12:45:01" clickable="false" bounds="[0,0][200,80]" />
      <node class="android.widget.Button" text="Checkout" clickable="true" bounds="[100,900][500,1020]" />
      <node class="android.widget.EditText" hint="Search 'pizza'" clickable="true" bounds="[40,120][1000,220]" />
    </hierarchy>
  `;
  const screen = parseAndroidTree(xml, { app: "com.example.shop" });
  assert.equal(screen.elements.length, 3);
  assert.equal(screen.elements[1].label, "Checkout");
  assert.deepEqual([screen.elements[1].x, screen.elements[1].y], [300, 960]);

  const rendered = renderAndroidTree(screen);
  assert.match(rendered, /2 Button "Checkout" \(300,960\) \[clickable\]/);

  const sig1 = settleSignature(screen);
  const sig2 = settleSignature(parseAndroidTree(xml.replace("12:45:01", "12:45:02").replace("pizza", "sushi"), { app: "com.example.shop" }));
  assert.equal(sig1, sig2);
});

test("MCP handler supports full 9-tool JSON-RPC lifecycle end to end", async () => {
  const calls = [];
  const mockBridge = {
    async listApps() {
      return ["com.android.settings", "com.example.shop"];
    },
    async launchApp(pkg) {
      calls.push(["launch", pkg]);
    },
    async getSnapshot({ includeScreenshot }) {
      return {
        screen: parseAndroidTree(
          `<node class="android.widget.Button" text="Add to Cart" clickable="true" bounds="[100,200][300,300]" />
           <node class="android.widget.EditText" text="" hint="Address" clickable="true" bounds="[100,400][600,500]" />`,
          { app: "com.example.shop" }
        ),
        screenshotBase64: includeScreenshot ? Buffer.from("fakejpg").toString("base64") : null,
      };
    },
    async tap(x, y) {
      calls.push(["tap", x, y]);
    },
    async swipe(...args) {
      calls.push(["swipe", ...args]);
    },
    async setText(text) {
      calls.push(["setText", text]);
    },
    async pressKey(key) {
      calls.push(["key", key]);
    },
  };

  const handle = createAndroidMcpHandler(mockBridge);
  const init = await handle({ jsonrpc: "2.0", id: 1, method: "initialize" });
  assert.equal(init.result.serverInfo.name, "open-computer-use-android");

  const list = await handle({ jsonrpc: "2.0", id: 2, method: "tools/list" });
  assert.equal(list.result.tools.length, ANDROID_TOOLS.length);

  const state = await handle({ jsonrpc: "2.0", id: 3, method: "tools/call", params: { name: "get_app_state", arguments: { app: "com.example.shop" } } });
  assert.equal(state.result.content.length, 2);
  assert.match(state.result.content[0].text, /Add to Cart/);
  assert.equal(state.result.content[1].mimeType, "image/jpeg");

  const q = await handle({ jsonrpc: "2.0", id: 4, method: "tools/call", params: { name: "query", arguments: { text: "cart" } } });
  assert.match(q.result.content[0].text, /Add to Cart/);

  await handle({ jsonrpc: "2.0", id: 5, method: "tools/call", params: { name: "click", arguments: { element_index: "1" } } });
  await handle({ jsonrpc: "2.0", id: 6, method: "tools/call", params: { name: "set_value", arguments: { element_index: "2", value: "221B Baker St" } } });
  await handle({ jsonrpc: "2.0", id: 7, method: "tools/call", params: { name: "scroll", arguments: { direction: "down" } } });
  await handle({ jsonrpc: "2.0", id: 8, method: "tools/call", params: { name: "press_key", arguments: { key: "back" } } });

  assert.deepEqual(calls, [
    ["launch", "com.example.shop"],
    ["tap", 200, 250],
    ["tap", 350, 450],
    ["setText", "221B Baker St"],
    ["swipe", 540, 1700, 540, 600, 280],
    ["key", "back"],
  ]);
});
