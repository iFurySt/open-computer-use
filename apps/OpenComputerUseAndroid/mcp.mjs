#!/usr/bin/env node
// Zero-dependency MCP stdio server for OpenComputerUseAndroid.
// Exposes the standard Open Computer Use tool surface over adb + persistent ocu.Agent.
import fs from "node:fs";
import readline from "node:readline";
import { fileURLToPath } from "node:url";
import { createAndroidBridge, renderAndroidTree, scaleScreenshotToDevice } from "./bridge.mjs";

export const ANDROID_TOOLS = [
  {
    name: "list_apps",
    description: "List installed launchable Android packages on the connected device/emulator.",
    inputSchema: { type: "object", properties: {}, required: [] },
  },
  {
    name: "get_app_state",
    description: "Capture the current Android accessibility tree (2-40 ms via persistent UiAutomation) and optional scaled JPEG screenshot.",
    inputSchema: {
      type: "object",
      properties: {
        app: { type: "string", description: "Optional Android package name to launch before reading state." },
        include_screenshot: { type: "boolean", description: "Include base64 JPEG screenshot (default true)." },
      },
      required: [],
    },
  },
  {
    name: "query",
    description: "Filter elements in the latest Android snapshot by text and/or role.",
    inputSchema: {
      type: "object",
      properties: {
        text: { type: "string", description: "Case-insensitive substring match against element label." },
        role: { type: "string", description: "Role class suffix (e.g. Button, EditText, TextView)." },
      },
      required: [],
    },
  },
  {
    name: "click",
    description: "Tap an element by element_index from the latest snapshot, or at (x, y) screenshot pixel coordinates.",
    inputSchema: {
      type: "object",
      properties: {
        element_index: { type: "string", description: "Element index from get_app_state." },
        x: { type: "number", description: "X coordinate in screenshot pixel coordinates." },
        y: { type: "number", description: "Y coordinate in screenshot pixel coordinates." },
      },
      required: [],
    },
  },
  {
    name: "scroll",
    description: "Scroll up, down, left, or right on the Android screen (accessibility scroll with screen-relative swipe fallback).",
    inputSchema: {
      type: "object",
      properties: {
        direction: { type: "string", enum: ["up", "down", "left", "right"] },
        pages: { type: "number", description: "Number of pages to scroll (default 1)." },
      },
      required: ["direction"],
    },
  },
  {
    name: "drag",
    description: "Drag from (from_x, from_y) to (to_x, to_y) in screenshot pixel coordinates.",
    inputSchema: {
      type: "object",
      properties: {
        from_x: { type: "number" },
        from_y: { type: "number" },
        to_x: { type: "number" },
        to_y: { type: "number" },
      },
      required: ["from_x", "from_y", "to_x", "to_y"],
    },
  },
  {
    name: "type_text",
    description: "Type text into the focused Android field via in-process KeyCharacterMap injection.",
    inputSchema: {
      type: "object",
      properties: { text: { type: "string" } },
      required: ["text"],
    },
  },
  {
    name: "set_value",
    description: "Atomically set the full Unicode text of an editable element by element_index via accessibility settextat.",
    inputSchema: {
      type: "object",
      properties: {
        element_index: { type: "string" },
        value: { type: "string" },
      },
      required: ["element_index", "value"],
    },
  },
  {
    name: "press_key",
    description: "Send a named Android key event (back, home, enter, tab, delete, up, down, left, right).",
    inputSchema: {
      type: "object",
      properties: { key: { type: "string" } },
      required: ["key"],
    },
  },
];

export function createAndroidMcpHandler(bridge) {
  let lastSnapshot = null;
  let lastShotDims = { deviceWidth: 0, deviceHeight: 0, screenshotWidth: 0, screenshotHeight: 0 };

  async function callTool(name, args = {}) {
    switch (name) {
      case "list_apps": {
        const pkgs = await bridge.listApps();
        return { content: [{ type: "text", text: JSON.stringify({ apps: pkgs }, null, 2) }] };
      }
      case "get_app_state": {
        if (args.app) await bridge.launchApp(args.app);
        const snap = await bridge.getSnapshot({ app: args.app ?? "", includeScreenshot: args.include_screenshot !== false });
        lastSnapshot = snap.screen;
        lastShotDims = {
          deviceWidth: snap.screen.width,
          deviceHeight: snap.screen.height,
          screenshotWidth: snap.screenshotWidth ?? snap.screen.width,
          screenshotHeight: snap.screenshotHeight ?? snap.screen.height,
        };
        const content = [{ type: "text", text: renderAndroidTree(snap.screen) }];
        if (snap.screenshotBase64) {
          content.push({ type: "image", data: snap.screenshotBase64, mimeType: "image/jpeg" });
        }
        return { content };
      }
      case "query": {
        const snap = lastSnapshot ?? (await bridge.getSnapshot({ includeScreenshot: false })).screen;
        lastSnapshot = snap;
        const qText = args.text ? String(args.text).toLowerCase() : null;
        const qRole = args.role ? String(args.role).toLowerCase() : null;
        const matches = snap.elements.filter((el) => {
          if (qText && !el.label.toLowerCase().includes(qText)) return false;
          if (qRole && el.role.toLowerCase() !== qRole) return false;
          return true;
        });
        return { content: [{ type: "text", text: JSON.stringify({ matches }, null, 2) }] };
      }
      case "click": {
        if (args.element_index !== undefined && args.element_index !== null) {
          const target = lastSnapshot?.elements.find((e) => String(e.index) === String(args.element_index));
          if (!target) {
            return { isError: true, content: [{ type: "text", text: `Unknown element_index ${args.element_index}; call get_app_state first.` }] };
          }
          await bridge.tap(target.x, target.y);
          return { content: [{ type: "text", text: `Tapped element ${target.index} ("${target.label}") at (${target.x}, ${target.y}).` }] };
        }
        if (typeof args.x === "number" && typeof args.y === "number") {
          const scaled = scaleScreenshotToDevice(args.x, args.y, lastShotDims);
          await bridge.tap(scaled.x, scaled.y);
          return { content: [{ type: "text", text: `Tapped (${scaled.x}, ${scaled.y}).` }] };
        }
        return { isError: true, content: [{ type: "text", text: "click requires element_index or x and y." }] };
      }
      case "scroll": {
        const dir = String(args.direction ?? "").toLowerCase();
        if (!["up", "down", "left", "right"].includes(dir)) {
          return { isError: true, content: [{ type: "text", text: `Invalid direction: ${dir}` }] };
        }
        const pages = Number.isFinite(Number(args.pages)) && Number(args.pages) > 0 ? Number(args.pages) : 1;
        const wholePages = Math.max(1, Math.round(pages));
        if (typeof bridge.scrollAccessibility === "function" && Number.isInteger(pages)) {
          let allOk = true;
          for (let i = 0; i < wholePages; i++) {
            if (!(await bridge.scrollAccessibility(dir))) {
              allOk = false;
              break;
            }
          }
          if (allOk) return { content: [{ type: "text", text: `Scrolled ${dir} (${pages} page(s)) via accessibility.` }] };
        }
        const w = lastSnapshot?.width || lastShotDims.deviceWidth || 1080;
        const h = lastSnapshot?.height || lastShotDims.deviceHeight || 2400;
        const frac = Math.min(0.75, Math.max(0.15, 0.45 * pages));
        const cx = Math.round(w / 2);
        const cy = Math.round(h / 2);
        const dy = Math.round((h * frac) / 2);
        const dx = Math.round((w * frac) / 2);
        const coords = {
          down: [cx, cy + dy, cx, cy - dy],
          up: [cx, cy - dy, cx, cy + dy],
          left: [cx - dx, cy, cx + dx, cy],
          right: [cx + dx, cy, cx - dx, cy],
        }[dir];
        await bridge.swipe(...coords, 280);
        return { content: [{ type: "text", text: `Scrolled ${dir} (${pages} page(s)).` }] };
      }
      case "drag": {
        const from = scaleScreenshotToDevice(args.from_x, args.from_y, lastShotDims);
        const to = scaleScreenshotToDevice(args.to_x, args.to_y, lastShotDims);
        await bridge.swipe(from.x, from.y, to.x, to.y, 350);
        return { content: [{ type: "text", text: `Dragged (${from.x},${from.y}) -> (${to.x},${to.y}).` }] };
      }
      case "type_text": {
        await bridge.typeText(args.text ?? "");
        return { content: [{ type: "text", text: `Typed "${args.text ?? ""}".` }] };
      }
      case "set_value": {
        const target = lastSnapshot?.elements.find((e) => String(e.index) === String(args.element_index));
        if (!target) {
          return { isError: true, content: [{ type: "text", text: `Unknown element_index ${args.element_index}; call get_app_state first.` }] };
        }
        await bridge.setTextAt(target.x, target.y, args.value ?? "");
        return { content: [{ type: "text", text: `Set value on element ${target.index}.` }] };
      }
      case "press_key": {
        await bridge.pressKey(args.key);
        return { content: [{ type: "text", text: `Pressed ${args.key}.` }] };
      }
      default:
        return { isError: true, content: [{ type: "text", text: `Unsupported tool: ${name}` }] };
    }
  }

  return async function handleRpc(req) {
    const id = req.id ?? null;
    if (req.method === "initialize") {
      return {
        jsonrpc: "2.0",
        id,
        result: {
          protocolVersion: "2024-11-05",
          capabilities: { tools: {} },
          serverInfo: { name: "open-computer-use-android", version: "0.1.0" },
        },
      };
    }
    if (req.method === "notifications/initialized") return null;
    if (req.method === "tools/list") {
      return { jsonrpc: "2.0", id, result: { tools: ANDROID_TOOLS } };
    }
    if (req.method === "tools/call") {
      try {
        const result = await callTool(req.params?.name, req.params?.arguments ?? {});
        return { jsonrpc: "2.0", id, result };
      } catch (error) {
        return { jsonrpc: "2.0", id, result: { isError: true, content: [{ type: "text", text: String(error?.message ?? error) }] } };
      }
    }
    return { jsonrpc: "2.0", id, error: { code: -32601, message: `Method not found: ${req.method}` } };
  };
}

const isEntryPoint = (() => {
  try {
    return Boolean(process.argv[1]) && fs.realpathSync(process.argv[1]) === fs.realpathSync(fileURLToPath(import.meta.url));
  } catch {
    return false;
  }
})();

if (isEntryPoint) {
  const bridge = createAndroidBridge();
  const handle = createAndroidMcpHandler(bridge);
  const rl = readline.createInterface({ input: process.stdin });
  let chain = Promise.resolve();
  rl.on("line", (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    chain = chain.then(async () => {
      let req;
      try {
        req = JSON.parse(trimmed);
      } catch {
        return;
      }
      const resp = await handle(req);
      if (resp) process.stdout.write(`${JSON.stringify(resp)}\n`);
    });
  });
  rl.on("close", () => {
    chain.finally(() => bridge.close());
  });
}
