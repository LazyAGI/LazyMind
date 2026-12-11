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
const workflow = yaml.load(fs.readFileSync(new URL("../../.github/workflows/desktop-update-publish.yml", import.meta.url), "utf8"));

const { jobs } = workflow;

// These publication gates use boolean/string comparisons and Actions status
// functions. Evaluate those exact expressions with the caller's actual inputs.
function enabled(condition, verification = "success", platform = "macos", ready = false) {
  if (condition === undefined) return true;
  return vm.runInNewContext(condition.replace(/^\$\{\{\s*|\s*\}\}$/g, ""), {
    inputs: { platform, update_track: "tag", unsigned_update_test: false, mac_native_evidence_ready: ready },
    github: { event_name: "push", ref_type: "tag", ref_protected: true },
    matrix: { platform }, vars: { LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: '{"mode":"windows-policy"}' }, fromJSON: JSON.parse,
    needs: { verify: { result: verification }, publish: { outputs: { lanes: '["macos"]' } } }, cancelled: () => false, failure: () => verification === "failure",
  });
}

function expand(value, context) {
  return String(value).replace(/\$\{\{\s*(.+?)\s*\}\}/g, (_, name) => {
    const bound = vm.runInNewContext(name, context);
    assert.notEqual(bound, undefined, `Unbound workflow value ${name}`);
    return String(bound);
  });
}

// External build/native tools emit distinguishable evidence for each platform.
// The workflow owns transfer, plan arguments, digest comparisons and their order.
const fixtureTools = `
go() { :; }
uv() {
  while [[ "$1" != python ]]; do shift; done
  shift; local tool="$1" output="" plan="" evidence="" history="" current="" platform="" verify=false
  shift
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --verify-source-only) verify=true; shift; continue ;;
      --output|--output-dir) output="$2" ;;
      --current) current="$2" ;;
      --plan) plan="$2" ;;
      --history) history="$2" ;;
      --evidence) evidence="$2" ;;
      --platform) platform="$2" ;;
      --repo|--baseline|--validator) ;;
      *) return 90 ;;
    esac
    shift 2
  done
  mkdir -p "$output"
  if [[ "$tool" == */verify-update-ci-pairs.py ]]; then
    [[ -f "$plan/expected-policy-sha256" ]] || return 91
    mkdir -p "$output/records/$platform" "$output/evidence/$platform"
    if [[ "$PUBLIC_STATE" != absent ]]; then
      echo "$platform source" > "$output/records/$platform/source"
      echo "$platform passed" > "$output/evidence/$platform/report"
    fi
    cp "$plan/expected-policy-sha256" "$output/$platform-policy-sha256"
  elif [[ "$tool" == */prepare-update-ci-plan.py ]]; then
    if [[ "$verify" != true && "$PUBLIC_STATE" != absent ]]; then
      [[ "$(cat "$history/$LANE/source")" == "$LANE source" ]] || return 92
      [[ "$(cat "$evidence/$LANE/report")" == "$LANE passed" ]] || return 93
    fi
    printf '%s\\n' "$PUBLIC_STATE" > "$output/expected-policy-sha256"
    if [[ "$verify" != true ]]; then touch "$RUNNER_TEMP/plan-produced"; fi
  else
    return 94
  fi
}`;

function runShell(step, context, cwd, publicState) {
  const env = { PATH: process.env.PATH, RUNNER_TEMP: context.runner.temp,
    PUBLIC_STATE: publicState, LANE: context.inputs.platform };
  for (const [name, value] of Object.entries(step.env || {})) env[name] = expand(value, context);
  return spawnSync("bash", ["-euc", fixtureTools + "\n" + step.run], { cwd, env, encoding: "utf8" });
}

for (const [platform, scenario] of [
  ["macos", "signed public baseline"], ["windows", "signed public baseline"],
  ["macos", "new channel (404)"], ["windows", "new channel (404)"],
]) {
  test(`${platform} empty source run transfers native evidence through publication: ${scenario}`, { skip: process.platform === "win32" }, t => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "lm-baseline-flow-"));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const state = scenario.includes("404") ? "absent" : "1".repeat(64);
    const ctx = { steps: { existing_branch: { outputs: {} } }, inputs: { platform, update_track: "tag", unsigned_update_test: false },
      github: { event_name: "push", ref_type: "tag", ref_protected: true, run_id: "45142962799" },
      vars: { LAZYMIND_PUBLISH_MAC_CONFIG_JSON: '{"mode":"official"}', LAZYMIND_PUBLISH_WINDOWS_CONFIG_JSON: '{"mode":"windows-policy"}', LAZYMIND_MAC_UPDATE_CONFIG_JSON: '{"mode":"official"}', LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: '{"mode":"windows-policy"}', LAZYMIND_UPDATE_MODELSCOPE_REPO: "fixture/updates" } };
    const archives = new Map();
    const worker = path.join(dir, platform);
    fs.mkdirSync(path.join(worker, "local/local-runtime-manager"), { recursive: true });
    const verifyContext = { ...ctx, runner: { temp: worker }, matrix: { platform } };
    for (const step of jobs.verify.steps) {
      if (!enabled(step.if, "success", platform)) continue;
      if (step.run?.includes("prepare-update-ci-plan.py")) {
        const r = runShell(step, verifyContext, worker, state);
        assert.equal(r.status, 0, r.stderr);
      }
      if (step.uses?.startsWith("actions/upload-artifact@")) {
        archives.set(expand(step.with.name, verifyContext), path.join(worker, expand(step.with.path, verifyContext)));
      }
    }
    const work = path.join(dir, "publisher");
    fs.mkdirSync(work);
    const context = { ...ctx, runner: { temp: work } };
    let planning;
    for (const step of jobs.publish.steps) {
      if (step.uses?.startsWith("actions/download-artifact@") && step.with?.name?.includes("desktop-format-evidence")) {
        if (!enabled(step.if, "success", platform)) continue;
        const name = expand(step.with.name, context);
        assert.ok(archives.has(name), `publication requested another run's artifact: ${name}`);
        fs.cpSync(archives.get(name), path.join(work, expand(step.with.path, context)), { recursive: true });
      }
      if (step.run?.includes("prepare-update-ci-plan.py") && enabled(step.if, "success", platform)) {
        planning = runShell(step, context, work, state);
        break;
      }
    }
    assert.ok(planning, "the current build must prepare a publication plan");
    assert.equal(planning.status, 0, planning.stderr);
    assert.ok(fs.existsSync(path.join(work, "plan-produced")));
  });
}

test("a current official build still verifies signed history when no GitHub run is available", () => {
  assert.ok(enabled(jobs.verify.if), "when a public policy exists, the native job must verify its latest release");
});

test("automatic promotion never skips the native baseline gate for an existing channel", () => {
  assert.ok(enabled(jobs.publish.if, "success"));
  assert.equal(enabled(jobs.publish.if, "failure"), false);
  assert.equal(enabled(jobs.publish.if, "skipped"), false, "skipped verification cannot authorize an existing policy");
});

test("only a macOS caller with current-attempt evidence can replace reusable native verification", () => {
  const input = workflow.on.workflow_call.inputs.mac_native_evidence_ready;
  assert.equal(input.type, "boolean");
  assert.equal(input.default, false);
  assert.equal(enabled(jobs.verify.if, "success", "macos", true), false);
  assert.equal(enabled(jobs.verify.if, "success", "windows", true), true);
  const validate = jobs.verify.steps.find(step => step.name === "Validate publication platform");
  const invalid = spawnSync("bash", ["-ec", validate.run], {
    env: { PATH: process.env.PATH, PLATFORM: "windows", MAC_NATIVE_EVIDENCE_READY: "true", UNSIGNED_TEST: "false", UPDATE_TRACK: "branch" },
    encoding: "utf8",
  });
  assert.equal(invalid.status, 1);
  assert.match(invalid.stdout, /only for macOS/);
  assert.equal(enabled(jobs.publish.if, "skipped", "macos", true), true);
  for (const status of ["success", "failure", "cancelled"]) {
    assert.equal(enabled(jobs.publish.if, status, "macos", true), false);
  }
  for (const status of ["success", "skipped"]) {
    assert.equal(enabled(jobs.publish.if, status, "windows", true), false);
  }
  assert.equal(enabled(jobs.test_installed_upgrade.if, "success", "macos", true), false);
});

test("macOS native evidence, release and public signing records belong to this attempt", () => {
  const downloads = jobs.publish.steps.filter(step => step.uses?.startsWith("actions/download-artifact@") &&
    ["publication/current-${{ inputs.platform }}", "verification"].includes(step.with.path));
  assert.equal(downloads.length, 2);
  const save = jobs.publish.steps.find(step => step.name === "Save public publication records");
  for (const attempt of [1, 2]) {
    for (const unsigned of [true, false]) {
      const context = { inputs: { platform: "macos", mac_native_evidence_ready: true, unsigned_update_test: unsigned },
        github: { run_id: 154, run_attempt: attempt }, format: (template, value) => template.replace("{0}", value) };
      assert.equal(expand(jobs.publish["runs-on"], context), "ubuntu-latest");
      assert.deepEqual(downloads.map(step => expand(step.with.name, context)),
        [`desktop-update-macos-154-${attempt}`, `desktop-format-evidence-macos-154-${attempt}`]);
      assert.ok(downloads.every(step => step.with["digest-mismatch"] === "error"));
      assert.equal(expand(save.with.name, context), `desktop-update-policy-macos-154-${attempt}`);
      context.inputs.mac_native_evidence_ready = false;
      assert.deepEqual(downloads.map(step => expand(step.with.name, context)),
        ["desktop-update-macos-154", "desktop-format-evidence-macos-154"]);
      assert.equal(expand(save.with.name, context), unsigned ? "desktop-update-policy-154" : "desktop-update-policy-macos-154");
    }
  }
});

test("the publication lock covers the retained Mac or a smoke-only retry of the successful publication", () => {
  assert.equal(workflow.concurrency.group, "desktop-update-publication");
  const hold = jobs.wait_for_macos_upgrade;
  assert.equal(hold.needs, "publish");
  assert.ok(hold["timeout-minutes"] > 150);
  assert.deepEqual(hold.permissions, { contents: "read", actions: "read" });
  assert.equal(hold.environment, undefined);
  assert.equal(hold.steps[0].with.ref, "${{ github.sha }}");
  assert.equal(hold.steps[0].with["persist-credentials"], false);
  assert.match(hold.steps[0].with["sparse-checkout"], /local\/local-runtime-manager/);
  const published = jobs.publish.steps.find(s => s.id === "published");
  assert.equal(jobs.publish.outputs.publish_attempt, "${{ steps.published.outputs.attempt }}");
  assert.match(published.run, /set -euo pipefail[\s\S]*publish-desktop-update\.py[\s\S]*echo "attempt=\$\{GITHUB_RUN_ATTEMPT\}" >> "\$\{GITHUB_OUTPUT\}"/);

  const ctx = { inputs: { platform: "macos", mac_native_evidence_ready: true, skip_installed_upgrade: false },
    github: { run_id: "42", run_attempt: "9" }, fromJSON: JSON.parse,
    needs: { publish: { result: "success", outputs: { publish_attempt: "9", lanes: '[{"platform":"macos"}]' } } } };
  for (const attempt of ["9", "10", "11"]) {
    ctx.github.run_attempt = attempt;
    assert.equal(expand(hold.if, ctx), "true");
    const active = hold.steps.filter(step => !step.if || vm.runInNewContext(step.if, ctx));
    if (attempt === "9") {
      assert.equal(expand(hold["runs-on"], ctx), "ubuntu-latest");
      assert.equal(active.length, 2);
      assert.deepEqual(active[1].env, { GH_TOKEN: "${{ github.token }}" });
      assert.match(active[1].run, /wait-macos-release-job\.py smoke$/);
    } else {
      assert.equal(expand(hold["runs-on"], ctx), "macos-15");
      assert.ok(!active.some(s => s.run?.includes("wait-macos-release-job")));
      const download = active.filter(s => s.uses?.startsWith("actions/download-artifact@"));
      assert.equal(download.length, 1);
      assert.equal(expand(download[0].with.name, ctx), "desktop-format-evidence-macos-42-9");
      assert.equal(download[0].with["digest-mismatch"], "error");
      const retry = active.find(s => s.run?.includes("run-published-upgrade-smoke.py run"));
      const native = jobs.test_installed_upgrade.steps.find(s => s.run?.includes("run-published-upgrade-smoke.py run"));
      assert.equal(retry.run, native.run);
      assert.deepEqual(retry.env, native.env);
      assert.match(retry.run, /go build[\s\S]*run-published-upgrade-smoke\.py run/);
      assert.doesNotMatch(JSON.stringify(active), /secrets\.|publish-desktop-update\.py|--key-file/);
      const upload = active.filter(s => s.uses?.startsWith("actions/upload-artifact@"));
      assert.equal(upload.length, 1);
      assert.equal(expand(upload[0].with.name, ctx), `desktop-installed-upgrade-macos-42-${attempt}`);
      assert.match(upload[0].with.path, /installed-upgrade\.json$/);
    }
  }
  for (const [result, publishedAttempt, lanes, skip, ready] of [
    ["failure", "9", "[{}]", false, true], ["success", "", "[{}]", false, true], ["success", "12", "[{}]", false, true],
    ["success", "9", "[]", false, true], ["success", "9", "", false, true],
    ["success", "9", "[{}]", true, true], ["success", "9", "[{}]", false, false],
  ]) {
    ctx.needs.publish = { result, outputs: { publish_attempt: publishedAttempt, lanes } };
    Object.assign(ctx.inputs, { skip_installed_upgrade: skip, mac_native_evidence_ready: ready });
    assert.equal(expand(hold.if, ctx), "false");
  }
});
