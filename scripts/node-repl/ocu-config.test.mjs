import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync, readFileSync, writeFileSync, statSync, cpSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { configCommand, configPath, inspectConfig } from "./ocu-config.mjs";
import { main } from "./open-computer-use-cli.mjs";
function fixture(t) {
  const directory = mkdtempSync(path.join(tmpdir(), "ocu-config-test-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  return { HOME: directory, OPEN_COMPUTER_USE_CONFIG_FILE: path.join(directory, "config.json") };
}
test("config paths and read-only defaults", t => {
  const env = fixture(t);
  assert.equal(configPath({ HOME: "/users/test" }), "/users/test/.config/ocu/config.json");
  assert.equal(configPath({ XDG_CONFIG_HOME: "/settings" }), "/settings/ocu/config.json");
  assert.throws(() => configPath({ XDG_CONFIG_HOME: "relative" }), /absolute/);
  assert.equal(inspectConfig(env).values["image.format"], "png");
  assert.throws(() => statSync(env.OPEN_COMPUTER_USE_CONFIG_FILE), /ENOENT/);
});
test("persistent settings, environment precedence and reset", t => {
  const env = fixture(t);
  configCommand(["set", "image.format", "jpg"], env);
  configCommand(["set", "image.maxLongEdgePixels", "640"], env);
  assert.equal(inspectConfig(env).values["image.format"], "jpg");
  const report = inspectConfig({ ...env, OPEN_COMPUTER_USE_IMAGE_MAX_DIMENSION: "800" });
  assert.equal(report.values["image.maxLongEdgePixels"], 800);
  assert.equal(report.sources["image.maxLongEdgePixels"], "env");
  assert.equal(inspectConfig({ ...env, OPEN_COMPUTER_USE_IMAGE_MAX_DIMENSION: "NaN" }).values["image.maxLongEdgePixels"], 640);
  configCommand(["reset", "image.format"], env);
  assert.equal(inspectConfig(env).values["image.format"], "png");
  assert.equal(statSync(env.OPEN_COMPUTER_USE_CONFIG_FILE).mode & 0o777, 0o600);
});
test("invalid settings and malformed files never overwrite existing content", t => {
  const env = fixture(t);
  configCommand(["set", "image.format", "jpg"], env);
  const before = readFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, "utf8");
  for (const [key, value] of [["image.maxLongEdgePixels", "0"], ["image.maxBytes", "Infinity"], ["image.byteBudgetMinScale", "1.2"], ["image.format", "gif"], ["safety.global", "1"]]) {
    assert.throws(() => configCommand(["set", key, value], env));
  }
  assert.equal(readFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, "utf8"), before);
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, "broken");
  assert.throws(() => configCommand(["set", "image.format", "png"], env), /Cannot read config/);
  assert.equal(readFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, "utf8"), "broken");
});
test("unknown config fields are preserved on writes", t => {
  const env = fixture(t);
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, JSON.stringify({ future: { enabled: true }, image: { future: "keep" } }));
  configCommand(["set", "image.format", "jpg"], env);
  const saved = JSON.parse(readFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE));
  assert.equal(saved.future.enabled, true);
  assert.equal(saved.image.future, "keep");
});
test("launcher config works without native artifacts or spawning", async t => {
  const env = fixture(t), output = [];
  const exit = await main({ packageRoot: env.HOME, platformPackages: {}, env, argv: ["config", "list", "--json"], output: { write: s => output.push(s) }, spawnFn: () => { throw new Error("unexpected spawn"); } });
  assert.equal(exit, 0);
  assert.equal(JSON.parse(output.join("")).values["image.format"], "png");
});

test("staged npm launcher includes config module and persists without a native launch", t => {
  const env = fixture(t);
  const root = path.join(env.HOME, "repo");
  const source = fileURLToPath(new URL("../../", import.meta.url));
  mkdirSync(root);
  for (const entry of ["scripts", "skills", "plugins", ".agents", "LICENSE", "THIRD_PARTY_NOTICES.md"]) cpSync(path.join(source, entry), path.join(root, entry), { recursive: true });
  // Debug packaging fixtures only: config must never execute these native
  // artifacts. Release packaging separately validates real signed binaries.
  for (const relative of ["Open Computer Use.app/Contents/MacOS/OpenComputerUse", "linux/arm64/open-computer-use", "linux/amd64/open-computer-use", "windows/arm64/open-computer-use.exe", "windows/amd64/open-computer-use.exe"]) {
    const file = path.join(root, "dist", relative);
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, "fixture", { mode: 0o755 });
  }
  const build = spawnSync(process.execPath, [path.join(root, "scripts/npm/build-packages.mjs"), "--configuration", "debug", "--skip-build"], { encoding: "utf8" });
  assert.equal(build.status, 0, build.stderr);
  const pluginAdapter = path.join(root, "dist/npm/open-computer-use/plugins/open-computer-use/scripts/open-computer-use-repl.mjs");
  const imported = spawnSync(process.execPath, ["--input-type=module", "-e", `await import(${JSON.stringify(pathToFileURL(pluginAdapter).href)})`], {
    encoding: "utf8",
    // An accidental CLI launch must fail even on a developer machine with OCU installed.
    env: { ...process.env, OPEN_COMPUTER_USE_NATIVE_COMMAND: path.join(env.HOME, "must-not-launch-native") },
    timeout: 10000,
  });
  assert.equal(imported.status, 0, imported.stderr);
  const launcher = path.join(root, "dist/npm/open-computer-use/bin/open-computer-use");
  const run = spawnSync(process.execPath, [launcher, "config", "set", "image.format", "jpg"], { env: { ...process.env, ...env }, encoding: "utf8" });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(inspectConfig(env).values["image.format"], "jpg");
});

test("explicit resize/drop settings, pixel-count threshold and nullable limits", t => {
  const env = fixture(t);
  configCommand(["set", "image.scaleDownAfterMaxSize", "false"], env);
  configCommand(["set", "image.discardBelowPixelCount", "4096"], env);
  configCommand(["set", "image.maxLongEdgePixels", "null"], env);
  configCommand(["set", "image.format", "webp"], env);
  const values = inspectConfig(env).values;
  assert.equal(values["image.scaleDownAfterMaxSize"], false);
  assert.equal(values["image.discardBelowPixelCount"], 4096);
  assert.equal(values["image.maxLongEdgePixels"], null);
  assert.equal(values["image.format"], "webp");
  assert.throws(() => configCommand(["set", "image.scaleDownAfterMaxSize", "yes"], env), /true or false/);
  assert.throws(() => configCommand(["set", "image.discardBelowPixelCount", "-1"], env));
});

test("removed byte budgets are rejected and stale values are ignored", t => {
  const env = fixture(t);
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, JSON.stringify({ image: { maxLongEdgePixels: 640, maxBytes: 1, byteBudgetMinScale: 0.01, minScale: 0.01 } }));
  const report = inspectConfig({ ...env, OPEN_COMPUTER_USE_IMAGE_MAX_BYTES: "1", OPEN_COMPUTER_USE_IMAGE_MIN_SCALE: "0.01" });
  assert.equal(report.values["image.maxLongEdgePixels"], 640);
  for (const key of ["image.maxBytes", "image.byteBudgetMinScale"]) {
    assert.equal(key in report.values, false);
    assert.throws(() => configCommand(["set", key, "1"], env), /Unknown setting/);
  }
});


test("retired display settings cannot enable placement", t => {
  const env = fixture(t);
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, JSON.stringify({ virtualDisplay: { enabled: true } }));
  env.OPEN_COMPUTER_USE_VIRTUAL_DISPLAY_ENABLED = "true";
  assert.equal(inspectConfig(env).values["virtualDisplay.enabled"], undefined);
  assert.throws(() => configCommand(["set", "virtualDisplay.enabled", "true"], env));
});

test("power.keepAwake persists independently and reports the effective source", t => {
  const env = fixture(t);
  const key = "power.keepAwake";
  assert.equal(configCommand(["get", key], env), "false");
  assert.equal(inspectConfig(env).sources[key], "default");
  configCommand(["set", "image.format", "jpg"], env);
  configCommand(["set", key, "true"], env);
  assert.deepEqual(JSON.parse(readFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE)), {
    image: { format: "jpg" }, power: { keepAwake: true },
  });
  assert.equal(configCommand(["get", key], env), "true");
  assert.equal(inspectConfig(env).sources[key], "file");
  for (const [raw, value] of [["0", false], ["1", true], ["false", false], ["true", true]]) {
    const report = inspectConfig({ ...env, OPEN_COMPUTER_USE_KEEP_AWAKE: raw });
    assert.equal(report.values[key], value);
    assert.equal(report.sources[key], "env");
    assert.deepEqual(report.warnings, []);
  }
  const invalid = inspectConfig({ ...env, OPEN_COMPUTER_USE_KEEP_AWAKE: "bad" });
  assert.equal(invalid.sources[key], "file");
  assert.equal(invalid.warnings.length, 1);
  assert.throws(() => configCommand(["set", key, "yes"], env));
  configCommand(["reset", key], env);
  assert.equal(inspectConfig(env).values[key], false);
  assert.equal(inspectConfig(env).values["image.format"], "jpg");
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, '{"power":{"keepAwake":1}}');
  assert.equal(inspectConfig(env).values[key], false);
  writeFileSync(env.OPEN_COMPUTER_USE_CONFIG_FILE, '{"power":false}');
  assert.throws(() => configCommand(["set", key, "true"], env), /power must be an object/);
});

test("lid prevention is independently opt-in and honors environment overrides", t => {
  const env = fixture(t), lid = "power.preventLidSleep";
  assert.equal(configCommand(["get", lid], env), "false");
  configCommand(["set", lid, "true"], env);
  assert.equal(inspectConfig(env).values["power.keepAwake"], false);
  assert.equal(inspectConfig(env).values[lid], true);
  for (const [raw, expected] of [["0", false], ["false", false], ["1", true], ["true", true]]) {
    const report = inspectConfig({ ...env, OPEN_COMPUTER_USE_PREVENT_LID_SLEEP: raw });
    assert.equal(report.values[lid], expected);
    assert.equal(report.sources[lid], "env");
  }
  configCommand(["set", "power.keepAwake", "true"], env);
  configCommand(["reset", lid], env);
  assert.equal(configCommand(["get", lid], env), "false");
  assert.equal(configCommand(["get", "power.keepAwake"], env), "true");
});
