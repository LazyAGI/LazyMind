import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
const read = name => fs.readFileSync(new URL(`../../.github/workflows/${name}.yml`, import.meta.url), "utf8").replace(/\r\n/g, "\n");

test("macOS derives the tag from the requested checkout when the dispatch itself runs on a tag", { skip: process.platform === "win32" }, t => {
  const electron = createRequire(new URL("../electron/package.json", import.meta.url));
  const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
  const step = yaml.load(read("macos-installer")).jobs["build-macos-installer"].steps.find(s => s.id === "release");
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "desktop-ci-ref-"));
  t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  const git = (...args) => execFileSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
  git("init", "-b", "feat-a");
  git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "fixture");
  git("tag", "v1.2.3");
  for (const [requested, tag] of [["feat-a", false], ["refs/heads/feat-a", false], [git("rev-parse", "HEAD"), false],
    ["refs/tags/v1.2.3", true], ["v1.2.3", true]]) {
    const output = path.join(cwd, "outputs");
    fs.writeFileSync(output, "");
    execFileSync("bash", ["-euc", step.run], { cwd, stdio: "pipe", env: { ...process.env,
      EXPLICIT_REF: requested, REQUESTED_REF: requested, OFFICIAL_REPOSITORY: "true", SIGNING_MODE: "auto", GITHUB_OUTPUT: output } });
    const lines = fs.readFileSync(output, "utf8").split("\n");
    assert.ok(lines.includes(`is_tag=${tag}`) && lines.includes(`official_release=${tag}`), requested);
  }
});

function assertConjunctiveGate(job, expectedTerms) {
  const gate = job.match(/^    if: (.+)$/m)?.[1].trim().replace(/^\$\{\{\s*|\s*\}\}$/g, "");
  assert.ok(gate, "publication job must gate execution");
  assert.doesNotMatch(gate, /\|\|/, "publication conditions cannot be alternatives");
  const terms = new Set(gate.split(/\s*&&\s*/));
  for (const term of expectedTerms) assert.ok(terms.has(term), `publication must require ${term}`);
}

test("macOS auto signing follows main and explicit signing modes remain available", { skip: process.platform === "win32" }, t => {
  const source = read("macos-installer");
  const begin = source.indexOf('          case "${SIGNING_MODE}" in');
  const end = source.indexOf('\n      - name:', begin);
  assert.ok(begin > 0 && end > begin);
  const script = source.slice(begin, end).split("\n").map(line => line.replace(/^          /, "")).join("\n");
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "lm-signing-mode-"));
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  for (const [mode, tag, official, expected] of [["auto", "", true, false], ["auto", "v1.0.0", true, true], ["auto", "v1.0.0", false, false], ["developer-id", "", false, true], ["adhoc", "v1.0.0", true, false]]) {
    const out = path.join(root, `${mode}-${tag}-${official}.txt`);
    execFileSync("bash", ["-euc", script], { env: { ...process.env, SIGNING_MODE: mode, release_tag: tag, OFFICIAL_REPOSITORY: String(official), GITHUB_OUTPUT: out }, stdio: "pipe" });
    assert.equal(fs.readFileSync(out, "utf8").trim(), `official_release=${expected}`);
  }
  assert.throws(() => execFileSync("bash", ["-euc", script], { env: { ...process.env, SIGNING_MODE: "unknown", release_tag: "", GITHUB_OUTPUT: path.join(root, "bad") }, stdio: "pipe" }));
  assert.doesNotMatch(script, /LazyAGI|github.repository/);
});

test("update configuration is injected into packaging when enabled", () => {
  for (const platform of ["macos", "windows"]) {
    const source = read(`${platform}-installer`);
    assert.match(source, /enable_updates:/);
    if (platform === "macos") {
      assert.match(source, /echo "LAZYMIND_UPDATE_BUILD_CONFIG_JSON=\$\{config\}" >> "\$\{GITHUB_ENV\}"/);
      assert.match(source, /LAZYMIND_DESKTOP_UPDATE_CONFIG_JSON: \$\{\{ env.LAZYMIND_UPDATE_BUILD_CONFIG_JSON \}\}/);
      assert.match(source, /name: Prepare immutable update artifacts\s*\n\s*if: steps.update_config.outcome == 'success'/);
      assert.match(source, /name: Upload immutable update artifacts\s*\n\s*if: steps.update_config.outcome == 'success'/);
    } else {
      assert.match(source, /vars\.LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON/);
      assert.match(source, /LAZYMIND_DESKTOP_UPDATE_CONFIG_JSON: \$\{\{ env.LAZYMIND_UPDATE_BUILD_CONFIG_JSON \}\}/);
      assert.match(source, /name: Prepare immutable update artifacts\s*\n\s*if:[^\n]*env\.LAZYMIND_WINDOWS_UPDATE_ENABLED/);
      assert.match(source, /name: Upload immutable update artifacts\s*\n\s*if:[^\n]*env\.LAZYMIND_WINDOWS_UPDATE_ENABLED/);
      assert.doesNotMatch(source, /LAZYMIND_UPDATE_POLICY_PRIVATE_KEY/);
    }
  }
  const windows = read("windows-installer");
  assert.match(windows, /if \(\$configuration\.mode -cne 'windows-policy'\) \{\s+throw /);
  assert.match(windows, /name: Build Windows installer\s*\n\s*if:[^\n]*env\.LAZYMIND_WINDOWS_UPDATE_ENABLED[^\n]*\n\s*env:\s*\n\s*WIN_CSC_LINK:/);
});

test("publication is callable only from a workflow and remains serialized", () => {
  const source = read("desktop-update-publish");
  assert.match(source, /on:\s*\n\s*workflow_call:/);
  assert.doesNotMatch(source, /workflow_dispatch:/);
  assert.doesNotMatch(source, /pull_request_target:|\n  push:/);
  assert.match(source, /group: desktop-update-publication\s*\n\s*cancel-in-progress: false/);
  assert.match(source, /environment:\s*(?:>-\s*)?\$\{\{[^}]*\bdesktop_updates\b/);
  assert.ok(source.indexOf('update-publisher" sign') < source.indexOf('python desktop/scripts/publish-desktop-update.py'));
  assert.match(source, /trap 'rm -f "\$\{key_path\}"' EXIT/);
  assert.match(source, /name: Remove signing material\s*\n\s*if: always\(\)/);
  const archive = source.slice(source.indexOf('name: Save public publication records'), source.indexOf('name: Remove signing material'));
  assert.doesNotMatch(archive, /private|pem|key_path/);
});

test("enabled Desktop Release gates each platform publication on its own verified build", () => {
  const release = read("desktop-release");
  const reusable = read("desktop-update-publish");
  const jobs = source => [...source.matchAll(/^  [a-z][\w-]*:\n([\s\S]*?)(?=^  [a-z][\w-]*:|$(?![\s\S]))/gm)].map(m => m[1]);
  const publishing = job => job.includes("uses: ./.github/workflows/desktop-update-publish.yml") && !job.includes("unsigned_update_test: true");
  assert.match(reusable, /^  workflow_call:/m);
  for (const platform of ["macos", "windows"]) {
    const direct = jobs(release).find(job => publishing(job) && new RegExp(`\\bneeds: *\\[?${platform}\\]? *$`, "m").test(job));
    if (direct) {
      assertConjunctiveGate(direct, ["vars.LAZYMIND_DESKTOP_UPDATES_ENABLED != 'false'", "vars.LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED != 'false'"]);
    } else {
      const build = jobs(release).find(job => job.includes(`uses: ./.github/workflows/${platform}-installer.yml`));
      assert.match(build, /enable_updates: .*vars\.LAZYMIND_DESKTOP_UPDATES_ENABLED == 'true'/);
      const nested = jobs(read(platform + "-installer")).find(publishing);
      assert.ok(nested, `missing gated ${platform} publication`);
      assertConjunctiveGate(nested, ["inputs.enable_updates", "vars.LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED != 'false'"]);
    }
  }
  assert.match(reusable, /uses: actions\/download-artifact@/);
  assert.match(reusable, /environment:\s*(?:>-\s*)?\$\{\{[^}]*\bdesktop_updates\b/);
});
