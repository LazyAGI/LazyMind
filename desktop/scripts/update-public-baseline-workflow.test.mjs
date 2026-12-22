import assert from "node:assert/strict";
import fs from "node:fs";
import { spawnSync } from "node:child_process";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";

const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const workflow = yaml.load(fs.readFileSync(new URL("../../.github/workflows/desktop-update-publish.yml", import.meta.url), "utf8"));
const { publish, verify } = workflow.jobs;

test("publishing verifies the signed baseline without a historical installation job", () => {
  assert.equal(verify, undefined);
  const download = publish.steps.find(step => step.name === "Download verified publication metadata");
  const plan = publish.steps.find(step => step.run?.includes('prepare-update-ci-plan.py'));
  const sign = publish.steps.find(step => step.run?.includes('update-publisher" sign'));
  assert.ok(download && plan && sign);
  assert.equal(download.with["digest-mismatch"], "error");
  assert.ok(publish.steps.indexOf(download) < publish.steps.indexOf(plan) && publish.steps.indexOf(plan) < publish.steps.indexOf(sign));
  assert.match(plan.run, /--release-metadata/);
  assert.match(plan.run, /--evidence\s+verification\/evidence\b/);
  assert.match(plan.run, /cmp .*expected-policy-sha256/);
});

test("macOS cross-format verification consumes published build artifacts outside the installer build", () => {
  for (const platform of ["macos"]) {
    const source = yaml.load(fs.readFileSync(new URL(`../../.github/workflows/${platform}-installer.yml`, import.meta.url), "utf8"));
    const buildID = `build-${platform}-installer`;
    const build = source.jobs[buildID];
    const needs = job => [job.needs ?? []].flat();
    const callsVerifier = step => step.run?.includes("verify-update-ci-pairs.py") && step.run.includes("--core-forward");
    assert.ok(build.steps.some(step => step.name === "Upload immutable update artifacts"), platform);
    assert.ok(!build.steps.some(callsVerifier), `Core migration verification ran inside the ${platform} build`);
    const proofJob = Object.entries(source.jobs).find(([, job]) => job.steps?.some(callsVerifier));
    assert.ok(proofJob, `missing standalone ${platform} publication verification`);
    const [proofID, verification] = proofJob;
    const waitsForBuild = needs(verification).includes(buildID) ||
      (platform === "macos" && needs(verification).includes("installer_ready") &&
        source.jobs.installer_ready.steps.some(step => step.run?.includes("wait-macos-release-job.py installer")));
    assert.ok(waitsForBuild, `${platform} verification must wait for a successful build or its validated handoff`);
    const publisher = source.jobs[platform === "windows" ? "publish-windows-branch" : "publish_macos_update"];
    assert.equal(publisher.uses, "./.github/workflows/desktop-update-publish.yml");
    assert.ok(needs(publisher).includes(proofID), `${platform} must wait for verified publication metadata`);
    assert.ok(verification.steps.some(step => step.uses?.startsWith("actions/download-artifact@") &&
      step.with?.name?.includes(`desktop-update-${platform}-`) && step.with["digest-mismatch"] === "error"));
    assert.ok(verification.steps.some(step => step.uses?.startsWith("actions/upload-artifact@") &&
      step.with?.name?.includes(`desktop-format-evidence-${platform}-`)));
  }
});

test("publication consumes metadata from the platform build and signs into a distinct artifact", () => {
  const downloads = publish.steps.filter(step => step.uses?.startsWith("actions/download-artifact@") &&
    ["publication/current-${{ inputs.platform }}", "verification"].includes(step.with.path));
  const save = publish.steps.find(step => step.name === "Save public publication records");
  assert.equal(publish["runs-on"], "ubuntu-latest");
  assert.ok(downloads.every(step => step.with["digest-mismatch"] === "error"));
  for (const platform of ["macos", "windows"]) {
    for (const attempt of [1, 2]) {
      const context = { inputs: { platform, macos_build_attempt: String(attempt), macos_evidence_attempt: String(attempt) }, github: { run_id: 154, run_attempt: attempt },
        format: (template, value) => template.replace("{0}", value) };
      const expand = value => value.replace(/\$\{\{\s*(.+?)\s*\}\}/g, (_, expression) => String(vm.runInNewContext(expression, context)));
      const run = platform === "macos" ? `154-${attempt}` : "154";
      assert.deepEqual(downloads.map(step => expand(step.with.name)),
        [`desktop-update-${platform}-${run}`, `desktop-format-evidence-${platform}-${run}`]);
      assert.equal(expand(save.with.name), `desktop-update-policy-${platform}-${run}`);
    }
  }
});

test("missing or inconsistent macOS producer attempts stop publication before download", { skip: process.platform === "win32" }, () => {
  const guard = publish.steps.find(step => step.env?.BUILD_ATTEMPT && step.env?.EVIDENCE_ATTEMPT);
  assert.ok(guard && publish.steps.indexOf(guard) < publish.steps.findIndex(s => s.uses?.startsWith("actions/download-artifact@")));
  const expand = (expr, inputs) => vm.runInNewContext(expr.replace(/^\$\{\{|\}\}$/g, ""), { inputs });
  assert.ok(expand(guard.if, { platform: "macos" }));
  assert.ok(!expand(guard.if, { platform: "windows" }));
  for (const [build, proof, valid] of [["1", "1", true], ["1", "2", true], ["2", "2", true], ["", "1"], ["1", ""], ["1", "3"],
    ["2", "1"], ["0", "1"], ["-1", "1"], ["1/other", "2"]]) {
    const inputs = { macos_build_attempt: build, macos_evidence_attempt: proof };
    const result = spawnSync("bash", ["-euc", guard.run], { env: { GITHUB_RUN_ATTEMPT: "2",
      BUILD_ATTEMPT: expand(guard.env.BUILD_ATTEMPT, inputs), EVIDENCE_ATTEMPT: expand(guard.env.EVIDENCE_ATTEMPT, inputs) } });
    assert.equal(result.status === 0, !!valid, JSON.stringify(inputs));
  }
});
