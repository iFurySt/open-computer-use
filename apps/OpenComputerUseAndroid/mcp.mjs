#!/usr/bin/env node
// Zero-dependency MCP stdio server for OpenComputerUseAndroid.
// Exposes the standard Open Computer Use tool surface over adb + persistent ocu.Agent.
import readline from "node:readline";
import { createAndroidBridge, renderAndroidTree } from "./bridge.mjs";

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
    description: "Tap an element by element_index from the latest snapshot, or at (x, y) pixel coordinates.",
    inputSchema: {
      type: "object",
      properties: {
        element_index: { type: "string", description: "Element index from get_app_state." },
        x: { type: "number", description: "X pixel coordinate." },
        y: { type: "number", description: "Y pixel coordinate." },
      },
      required: [],
    },
  },
  {
    name: "scroll",
    description: "Swipe up, down, left, or right on the Android screen.",
    inputSchema: {
      type: "object",
      properties: {
        direction: { type: "string", enum: ["up", "down", "left", "right"] },
        pages: { type: "number", description: "Scroll distance multiplier (default 1)." },
      },
      required: ["direction"],
    },
  },
  {
    name: "drag",
    description: "Drag from (from_x, from_y) to (to_x, to_y) in device pixel coordinates.",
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
    description: "Enter Unicode text into the focused Android input field via accessibility setText (~20 ms, no soft keyboard).",
    inputSchema: {
      type: "object",
      properties: { text: { type: "string" } },
      required: ["text"],
    },
  },
  {
    name: "set_value",
    description: "Tap an editable element by element_index and set its text via accessibility setText.",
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

  async function callTool(name, args = {}) {
    switch (name) {
      case "list_apps": {
        const pkgs = await bridge.listApps();
        return { content: [{ type: "text", text: JSON.stringify({ apps: pkgs }, null, 2) }] };
      }
      case "get_app_state": {
        if (args.app) await bridge.launchApp(args.app);
        const snap = await bridge.getSnapshot({ includeScreenshot: args.include_screenshot !== false });
        lastSnapshot = snap.screen;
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
          await bridge.tap(args.x, args.y);
          return { content: [{ type: "text", text: `Tapped (${Math.round(args.x)}, ${Math.round(args.y)}).` }] };
        }
        return { isError: true, content: [{ type: "text", text: "click requires element_index or x and y." }] };
      }
      case "scroll": {
        const dir = String(args.direction ?? "").toLowerCase();
        const coords = {
          down: [540, 1700, 540, 600],
          up: [540, 600, 540, 1700],
          left: [200, 1200, 900, 1200],
          right: [900, 1200, 200, 1200],
        }[dir];
        if (!coords) return { isError: true, content: [{ type: "text", text: `Invalid direction: ${dir}` }] };
        await bridge.swipe(...coords, 280);
        return { content: [{ type: "text", text: `Scrolled ${dir}.` }] };
      }
      case "drag": {
        await bridge.swipe(args.from_x, args.from_y, args.to_x, args.to_y, 350);
        return { content: [{ type: "text", text: `Dragged (${args.from_x},${args.from_y}) -> (${args.to_x},${args.to_y}).` }] };
      }
      case "type_text": {
        await bridge.setText(args.text ?? "");
        return { content: [{ type: "text", text: `Typed "${args.text ?? ""}".` }] };
      }
      case "set_value": {
        const target = lastSnapshot?.elements.find((e) => String(e.index) === String(args.element_index));
        if (!target) {
          return { isError: true, content: [{ type: "text", text: `Unknown element_index ${args.element_index}; call get_app_state first.` }] };
        }
        await bridge.tap(target.x, target.y);
        await bridge.setText(args.value ?? "");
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
    try {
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
        const result = await callTool(req.params?.name, req.params?.arguments ?? {});
        return { jsonrpc: "2.0", id, result };
      }
      return { jsonrpc: "2.0", id, error: { code: -32601, message: `Method not found: ${req.method}` } };
    } catch (error) {
      return { jsonrpc: "2.0", id, result: { isError: true, content: [{ type: "text", text: String(error?.message ?? error) }] } };
    }
  };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const bridge = createAndroidBridge();
  const handle = createAndroidMcpHandler(bridge);
  const rl = readline.createInterface({ input: process.stdin });
  rl.on("line", async (line) => {
    const trimmed = line.trim();
    if (!trimmed) return;
    let req;
    try {
      req = JSON.parse(trimmed);
    } catch {
      return;
    }
    const resp = await handle(req);
    if (resp) process.stdout.write(`${JSON.stringify(resp)}\n`);
  });
  rl.on("close", () => bridge.close());
}
