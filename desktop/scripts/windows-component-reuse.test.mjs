import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import vm from "node:vm";

const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const jobs = name => yaml.load(fs.readFileSync(new URL(`../../.github/workflows/${name}.yml`, import.meta.url), "utf8")).jobs;
const windows = jobs("windows-installer");
const producer = windows["publish-windows-rag"];
const steps = jobs("desktop-update-publish").publish.steps;
const github = { run_id: "81", sha: "a".repeat(40), ref_type: "branch", event_name: "workflow_dispatch" };
const enabled = (step, ctx) => vm.runInNewContext(step.if.replace(/^\$\{\{|\}\}$/g, ""), ctx);

test("only the successful same-source MS publisher hands off its small Windows catalog", () => {
  assert.ok(windows["publish-windows-branch"].needs.includes("publish-windows-rag"));
  const publish = producer.steps.find(s => s.run?.includes("publish-python-components.py"));
  const proof = producer.steps.find(s => s.uses?.startsWith("actions/upload-artifact@"));
  assert.ok(proof && producer.steps.indexOf(proof) > producer.steps.indexOf(publish));
  assert.ok(!publish["continue-on-error"] && !proof["continue-on-error"]);
  assert.doesNotMatch(proof.if, /always|failure|cancelled/);
  for (const [host, sha, signer, expected] of [["ms", github.sha, "true", true], ["hf", github.sha, "true", false],
    ["ms", "b".repeat(40), "true", false], ["ms", github.sha, "false", false]]) {
    const ctx = { matrix: { host }, github, inputs: {}, env: { LAZYMIND_WINDOWS_EXISTING_BRANCH_SIGNER: signer },
      needs: { "build-windows-installer": { outputs: { source_sha: sha } } } };
    assert.equal(Boolean(enabled(proof, ctx)), expected);
  }
  assert.equal(proof.with.path, "desktop/dist/python-components/windows-amd64/python-components.json");
  assert.equal(proof.with["if-no-files-found"], "error");
  assert.equal(proof.with.overwrite, true);
  const download = steps.find(s => s.with?.path === "publication/components");
  assert.equal(download.with.name, proof.with.name);
  assert.equal(proof.with.name.replace(/\$\{\{ (.*?) \}\}/g, (_, expr) => vm.runInNewContext(expr, { github })),
    `verified-windows-rag-81-${github.sha}`);
  assert.equal(download.with["digest-mismatch"], "error");
  assert.ok(!download["continue-on-error"] && !download.with["run-id"]);
  assert.ok(!steps.some(s => s.with?.name === "windows-rag-publication"));
});

test("policy rechecks the matching Windows tag catalog before publishing and rejects drift", { skip: process.platform === "win32" }, t => {
  const step = steps.find(s => s.run?.includes("--check-windows-catalog"));
  const download = steps.find(s => s.with?.path === "publication/components");
  assert.ok(step && steps.indexOf(download) < steps.indexOf(step));
  assert.ok(steps.indexOf(step) < steps.findIndex(s => s.run?.includes("publish-desktop-update.py")));
  assert.ok(!step["continue-on-error"]);
  assert.equal(step.if, download.if);
  assert.equal(steps.filter(s => s.run?.includes("publish-python-components.py")).length, 1);
  for (const [platform, update_track, explicit, expected] of [["windows", "branch", "", true],
    ["windows", "tag", "", false], ["macos", "branch", "", false], ["windows", "branch", "{}", false]]) {
    assert.equal(Boolean(enabled(step, { inputs: { platform, update_track }, vars: {
      LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON: "{}", LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON: explicit } })), expected);
  }
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "lm-ms-check-"));
  t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  for (const folder of ["publication/current-windows/r1", "publication/components"]) fs.mkdirSync(path.join(cwd, folder), { recursive: true });
  fs.writeFileSync(path.join(cwd, "publication/current-windows/r1/components.json"), "target");
  for (const [repo, catalog, status, ok] of [["test/repo", "target", 0, true], ["test/repo", "wrong", 0, false],
    ["wrong/repo", "target", 0, false], ["test/repo", "target", 9, false]]) {
    fs.writeFileSync(path.join(cwd, "publication/components/python-components.json"), catalog);
    const result = spawnSync("bash", ["-euc", 'uv() { echo "$*"; return "$STATUS"; }\n' + step.run],
      { cwd, encoding: "utf8", env: { PATH: process.env.PATH, EXISTING_BRANCH_PUBLIC_CONFIG: "{}", UPDATE_REPO: "test/repo",
        COMPONENT_REPO: repo, STATUS: String(status) } });
    assert.equal(result.status === 0, ok, result.stderr);
    if (ok) assert.match(result.stdout, /publish-python-components.py .*--check-windows-catalog.*--directory publication\/components --repo test\/repo/);
    else if (!status) assert.equal(result.stdout, "");
  }
});
