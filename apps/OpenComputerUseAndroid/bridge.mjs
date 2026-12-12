// Persistent Android UiAutomation bridge for OpenComputerUseAndroid.
// Uses two persistent channels instead of spawning adb + uiautomator per call:
//   1. ocu.Agent (app_process UiAutomation daemon): 2-40 ms tree reads without waiting for idle,
//      in-process input injection, atomic `settextat`, `text` typing, accessibility `scroll`,
//      on-device JPEG `shot`, and structural accessibility event timestamps for settle detection.
//   2. Persistent `adb shell` for app launches (`monkey`), package listing, and boot tuning.
import { spawn, execFile } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
export const DEFAULT_AGENT_JAR = path.join(HERE, "agent", "ocu-agent.dex.jar");
export const DEVICE_JAR_PATH = "/data/local/tmp/ocu-agent.jar";

export const ANDROID_KEYCODES = {
  back: 4,
  home: 3,
  enter: 66,
  return: 66,
  recents: 187,
  delete: 67,
  backspace: 67,
  tab: 61,
  search: 84,
  escape: 111,
  up: 19,
  down: 20,
  left: 21,
  right: 22,
};

/** Recommended emulator/device settings for low-latency computer use. */
export const ANDROID_BOOT_SETTINGS = [
  ["settings", "put", "global", "window_animation_scale", "0"],
  ["settings", "put", "global", "transition_animation_scale", "0"],
  ["settings", "put", "global", "animator_duration_scale", "0"],
  ["settings", "put", "system", "screen_off_timeout", "2147483647"],
  ["svc", "power", "stayon", "true"],
];

export function decodeXmlEntities(text) {
  return String(text ?? "")
    .replace(/&#x([0-9a-fA-F]+);/g, (_, hex) => String.fromCodePoint(parseInt(hex, 16)))
    .replace(/&#(\d+);/g, (_, dec) => String.fromCodePoint(parseInt(dec, 10)))
    .replaceAll("&quot;", '"')
    .replaceAll("&apos;", "'")
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&amp;", "&");
}

export function normalizeSteadyLabel(text) {
  const s = String(text ?? "").trim();
  if (/^search\s+['"“].*['"”]$/i.test(s)) return "Search";
  return s.replace(/\b\d{1,2}:\d{2}(?::\d{2})?\b/g, "##:##");
}

export function settleSignature(screen) {
  const items = (screen?.elements ?? []).map(
    (e) => `${normalizeSteadyLabel(e.label)}@${e.x},${e.y}${e.checked === undefined ? "" : e.checked ? "+" : "-"}`
  );
  return `${screen?.app ?? ""}|${items.join("|")}`;
}

/**
 * Framed binary request/response channel over a child process's stdin/stdout.
 * Wire protocol: "OK <byteLen>\n<byteLen bytes>" | "ERR <message>\n".
 */
export function createFramedChannel(child) {
  let buf = Buffer.alloc(0);
  const waiting = [];
  let dead = null;
  const fail = (error) => {
    dead = error;
    while (waiting.length) waiting.shift().reject(error);
  };

  child.stdout.on("data", (chunk) => {
    buf = buf.length ? Buffer.concat([buf, chunk]) : chunk;
    for (;;) {
      const nl = buf.indexOf(10);
      if (nl < 0) return;
      const head = buf.toString("latin1", 0, nl);
      if (head.startsWith("OK ")) {
        const n = Number(head.slice(3));
        if (!Number.isFinite(n) || n < 0) {
          buf = buf.subarray(nl + 1);
          continue;
        }
        if (buf.length < nl + 1 + n) return;
        const body = buf.subarray(nl + 1, nl + 1 + n);
        buf = buf.subarray(nl + 1 + n);
        waiting.shift()?.resolve(Buffer.from(body));
      } else if (head.startsWith("ERR ")) {
        buf = buf.subarray(nl + 1);
        waiting.shift()?.reject(new Error(`android-agent: ${head.slice(4)}`));
      } else {
        buf = buf.subarray(nl + 1);
      }
    }
  });

  child.on("exit", (code) => fail(new Error(`android-agent exited (${code})`)));
  child.on("error", fail);

  let chain = Promise.resolve();
  const send = (line, timeout = 15000) => {
    const p = chain.then(
      () =>
        new Promise((resolve, reject) => {
          if (dead) return reject(dead);
          const timer = setTimeout(() => {
            fail(new Error(`android-agent: no reply to ${String(line).split(" ")[0]} in ${timeout} ms`));
            try {
              child.kill();
            } catch {}
          }, timeout);
          waiting.push({
            resolve: (v) => {
              clearTimeout(timer);
              resolve(v);
            },
            reject: (e) => {
              clearTimeout(timer);
              reject(e);
            },
          });
          if (line !== null) child.stdin.write(`${line}\n`);
        })
    );
    chain = p.catch(() => {});
    return p;
  };

  return {
    send,
    get dead() {
      return dead;
    },
  };
}

/** One long-lived shell channel delimited by unique per-command end markers. */
export function createPersistentShell(child) {
  let out = "";
  let current = null;
  let dead = false;
  child.on("exit", () => {
    dead = true;
    const c = current;
    current = null;
    c?.reject(new Error("android-shell: shell exited"));
  });
  child.on("error", (err) => {
    dead = true;
    const c = current;
    current = null;
    c?.reject(err);
  });
  child.stdout.setEncoding("utf8");
  child.stdout.on("data", (chunk) => {
    out += chunk;
    if (!current) return;
    const at = out.indexOf(current.marker);
    if (at < 0) return;
    const rest = out.slice(at + current.marker.length);
    const nl = rest.indexOf("\n");
    if (nl < 0) return;
    const code = Number(rest.slice(0, nl));
    const text = out.slice(0, at);
    out = rest.slice(nl + 1);
    const c = current;
    current = null;
    c.resolve({ code, text });
  });

  let chain = Promise.resolve();
  let seq = 0;
  const run = (cmd, timeout = 30000) => {
    const p = chain.then(
      () =>
        new Promise((resolve, reject) => {
          if (dead) return reject(new Error("android-shell: shell exited"));
          const marker = `__OCU_END_${process.pid}_${++seq}__:`;
          const timer = setTimeout(() => {
            current = null;
            reject(new Error(`android-shell: ${cmd.split(" ")[0]} timed out`));
          }, timeout);
          current = {
            marker,
            resolve: (v) => {
              clearTimeout(timer);
              resolve(v);
            },
            reject: (e) => {
              clearTimeout(timer);
              reject(e);
            },
          };
          out = "";
          child.stdin.write(`${cmd}\nprintf '${marker}%d\\n' $?\n`);
        })
    );
    chain = p.catch(() => {});
    return p;
  };
  return { run, close: () => child.kill() };
}

/** Parses JPEG SOF0/SOF2 header for (width, height), or returns null. */
export function jpegDimensions(buf) {
  if (!Buffer.isBuffer(buf) || buf.length < 4 || buf[0] !== 0xff || buf[1] !== 0xd8) return null;
  let i = 2;
  while (i + 9 < buf.length) {
    if (buf[i] !== 0xff) {
      i += 1;
      continue;
    }
    const marker = buf[i + 1];
    if (marker === 0xc0 || marker === 0xc1 || marker === 0xc2) {
      return { height: buf.readUInt16BE(i + 5), width: buf.readUInt16BE(i + 7) };
    }
    if (marker === 0xd8 || marker === 0xd9 || marker === 0x01) {
      i += 2;
      continue;
    }
    const len = buf.readUInt16BE(i + 2);
    if (len < 2) break;
    i += 2 + len;
  }
  return null;
}

/** Scales a screenshot coordinate (x, y) back to device pixel coordinates. */
export function scaleScreenshotToDevice(x, y, { deviceWidth, deviceHeight, screenshotWidth, screenshotHeight } = {}) {
  if (deviceWidth > 0 && deviceHeight > 0 && screenshotWidth > 0 && screenshotHeight > 0) {
    return {
      x: Math.round((x * deviceWidth) / screenshotWidth),
      y: Math.round((y * deviceHeight) / screenshotHeight),
    };
  }
  return { x: Math.round(x), y: Math.round(y) };
}

/** Parses Android uiautomator / ocu.Agent XML into OCU-style indexed elements. */
export function parseAndroidTree(xml, { app = "" } = {}) {
  const elements = [];
  const nodeRe = /<node\b([^>]+)\/?>/g;
  const attrRe = /([a-zA-Z0-9_-]+)="([^"]*)"/g;
  let match;
  let idx = 1;
  let detectedApp = app;
  let maxX = 0;
  let maxY = 0;

  while ((match = nodeRe.exec(String(xml ?? "")))) {
    const attrs = {};
    let a;
    while ((a = attrRe.exec(match[1]))) {
      attrs[a[1]] = decodeXmlEntities(a[2]);
    }
    if (!detectedApp && attrs.package && attrs.package !== "com.android.systemui") {
      detectedApp = attrs.package;
    }
    const b = /^\[(\d+),(\d+)\]\[(\d+),(\d+)\]$/.exec(attrs.bounds ?? "");
    if (!b) continue;
    const x1 = Number(b[1]);
    const y1 = Number(b[2]);
    const x2 = Number(b[3]);
    const y2 = Number(b[4]);
    if (x2 > maxX) maxX = x2;
    if (y2 > maxY) maxY = y2;
    if (x2 <= x1 || y2 <= y1) continue;

    const label = (attrs.text || attrs["content-desc"] || attrs.hint || "").trim();
    const clickable = attrs.clickable === "true";
    const scrollable = attrs.scrollable === "true";
    const editable = attrs.class?.includes("EditText") || attrs.password === "true";
    if (!label && !clickable && !scrollable && !editable) continue;

    const role = (attrs.class ?? "View").split(".").pop();
    elements.push({
      index: idx++,
      role,
      label,
      resourceId: attrs["resource-id"] || undefined,
      clickable,
      scrollable,
      editable,
      password: attrs.password === "true",
      checked: attrs.checkable === "true" ? attrs.checked === "true" : undefined,
      x: Math.round((x1 + x2) / 2),
      y: Math.round((y1 + y2) / 2),
      bounds: [x1, y1, x2, y2],
    });
  }
  return { app: detectedApp || "", width: maxX, height: maxY, elements };
}

export function renderAndroidTree(screen) {
  const lines = [`App=${screen.app || "android"}`];
  for (const el of screen.elements) {
    const flags = [
      el.clickable ? "clickable" : null,
      el.editable ? "editable" : null,
      el.scrollable ? "scrollable" : null,
      el.password ? "password" : null,
    ].filter(Boolean);
    const suffix = flags.length ? ` [${flags.join(", ")}]` : "";
    lines.push(`${el.index} ${el.role} "${el.label}" (${el.x},${el.y})${suffix}`);
  }
  return lines.join("\n");
}

/** Creates a live Android device bridge backed by `adb` + persistent `ocu.Agent`. */
export function createAndroidBridge({
  adb = process.env.ADB_BIN ?? "adb",
  serial = process.env.ANDROID_SERIAL ?? "",
  agentJar = process.env.OCU_ANDROID_AGENT_JAR ?? DEFAULT_AGENT_JAR,
  spawnFn = spawn,
  execFn = execFile,
} = {}) {
  const adbArgs = (args) => (serial ? ["-s", serial, ...args] : args);
  const execAdb = (args, timeout = 15000) =>
    new Promise((resolve, reject) =>
      execFn(adb, adbArgs(args), { encoding: "utf8", timeout }, (err, stdout) => (err ? reject(err) : resolve(String(stdout))))
    );

  let agentProc = null;
  let agentChan = null;
  let shell = null;
  let cachedSize = null;

  async function ensureAgent() {
    if (agentChan && !agentChan.dead) return agentChan;
    if (!fs.existsSync(agentJar)) {
      throw new Error(`Android agent dex not found at ${agentJar}. Build it with apps/OpenComputerUseAndroid/agent/build.sh.`);
    }
    const localMd5 = crypto.createHash("md5").update(fs.readFileSync(agentJar)).digest("hex");
    const remoteMd5 = (await execAdb(["shell", `md5sum ${DEVICE_JAR_PATH} 2>/dev/null || echo none`]).catch(() => "none"))
      .trim()
      .split(/\s+/)[0];
    if (remoteMd5 !== localMd5) {
      await execAdb(["push", agentJar, DEVICE_JAR_PATH], 30000);
    }
    agentProc = spawnFn(adb, adbArgs(["shell", "-T", `CLASSPATH=${DEVICE_JAR_PATH}`, "app_process", "/system/bin", "ocu.Agent"]), {
      stdio: ["pipe", "pipe", "pipe"],
    });
    agentChan = createFramedChannel(agentProc);
    await agentChan.send(null, 10000); // wait for "ready"
    return agentChan;
  }

  function ensureShell() {
    if (!shell) {
      const proc = spawnFn(adb, adbArgs(["shell", "-T"]), { stdio: ["pipe", "pipe", "ignore"] });
      shell = createPersistentShell(proc);
    }
    return shell;
  }

  async function deviceSize() {
    if (cachedSize) return cachedSize;
    const { text } = await ensureShell().run("wm size");
    const m = /(\d+)x(\d+)/.exec(text);
    if (m) cachedSize = { width: Number(m[1]), height: Number(m[2]) };
    return cachedSize ?? { width: 1080, height: 2400 };
  }

  return {
    async listApps() {
      const { text } = await ensureShell().run("pm list packages -3 | sed 's/^package://' | sort");
      return text.split("\n").map((s) => s.trim()).filter(Boolean);
    },
    async launchApp(pkg) {
      const safePkg = String(pkg).replace(/'/g, "'\\''");
      const { code, text } = await ensureShell().run(
        `monkey -p '${safePkg}' -c android.intent.category.LAUNCHER 1 2>&1`
      );
      if (code !== 0) {
        throw new Error(`Failed to launch Android package '${pkg}' (exit ${code}): ${text.trim().slice(0, 200)}`);
      }
    },
    async getSnapshot({ app = "", includeScreenshot = true, maxSide = 720 } = {}) {
      const chan = await ensureAgent();
      const xmlBuf = await chan.send("dump");
      const screen = parseAndroidTree(xmlBuf.toString("utf8"), { app });
      const size = await deviceSize();
      screen.width = screen.width || size.width;
      screen.height = screen.height || size.height;

      let screenshotBase64 = null;
      let screenshotWidth = screen.width;
      let screenshotHeight = screen.height;
      if (includeScreenshot) {
        const jpg = await chan.send(`shot ${Math.round(maxSide)} 75`);
        screenshotBase64 = jpg.toString("base64");
        const dims = jpegDimensions(jpg);
        if (dims) {
          screenshotWidth = dims.width;
          screenshotHeight = dims.height;
        }
      }
      return { screen, screenshotBase64, screenshotWidth, screenshotHeight };
    },
    async tap(x, y) {
      const chan = await ensureAgent();
      await chan.send(`tap ${Math.round(x)} ${Math.round(y)}`);
    },
    async swipe(x1, y1, x2, y2, ms = 250) {
      const chan = await ensureAgent();
      await chan.send(`swipe ${Math.round(x1)} ${Math.round(y1)} ${Math.round(x2)} ${Math.round(y2)} ${Math.round(ms)}`);
    },
    async scrollAccessibility(direction) {
      const chan = await ensureAgent();
      const res = (await chan.send(`scroll ${direction}`)).toString("utf8").trim();
      return res === "ok" || res === "true";
    },
    async typeText(text) {
      const chan = await ensureAgent();
      const b64 = Buffer.from(String(text), "utf8").toString("base64");
      await chan.send(`text ${b64}`);
    },
    async setTextAt(x, y, text) {
      const chan = await ensureAgent();
      const b64 = Buffer.from(String(text), "utf8").toString("base64");
      await chan.send(`settextat ${Math.round(x)} ${Math.round(y)} ${b64}`);
    },
    async pressKey(key) {
      const code = ANDROID_KEYCODES[String(key).toLowerCase()] ?? Number(key);
      if (!Number.isFinite(code)) throw new Error(`Unsupported Android key: ${key}`);
      const chan = await ensureAgent();
      await chan.send(`key ${Math.round(code)}`);
    },
    async close() {
      try {
        await agentChan?.send("quit", 1000);
      } catch {}
      agentProc?.kill();
      shell?.close();
    },
  };
}
