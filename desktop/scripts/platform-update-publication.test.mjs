import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import test from "node:test";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../../", import.meta.url));
const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const load = file => yaml.load(fs.readFileSync(path.resolve(root, file), "utf8"));
const workflow = name => load(`.github/workflows/${name}.yml`);
const platforms = ["macos", "windows"];
const publisher = "./.github/workflows/desktop-update-publish.yml";
const calls = spec => Object.entries(spec.jobs).filter(([, j]) => j.uses === publisher);
const needs = job => [job.needs ?? []].flat();
function context(platform, event, result = "success") {
  const tag = event === "push";
  return { inputs: { platform, enable_updates: true, enable_unsigned_update_test: false, unsigned_update_test: false, use_current_run: true,
      publish_run_id: "", publish_from_version: "", windows_v3_run_id: "", windows_v3_from_version: "" },
    github: { event_name: event, ref: tag ? "refs/tags/v1.2.0" : "refs/heads/test",
      ref_name: tag ? "v1.2.0" : "test", ref_type: tag ? "tag" : "branch", ref_protected: tag, run_id: "81" },
    vars: { LAZYMIND_DESKTOP_UPDATES_ENABLED: "true", LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED: "true",
      LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: JSON.stringify({ mode: "windows-policy" }) },
    matrix: { platform }, needs: { verify: { result } }, cancelled: () => false, failure: () => result === "failure",
    success: () => result === "success", always: () => true, fromJSON: JSON.parse, toJSON: JSON.stringify,
    startsWith: (value, prefix) => value.startsWith(prefix),
    format: (template, ...args) => template.replace(/\{(\d+)\}/g, (_, i) => args[i]) };
}
function value(s, ctx) {
  if (typeof s !== "string") return s;
  const sole = /^\$\{\{\s*(.*?)\s*\}\}$/.exec(s);
  if (sole) return vm.runInNewContext(sole[1], ctx, { timeout: 300 });
  return s.replace(/\$\{\{\s*(.*?)\s*\}\}/g, (_, expression) => vm.runInNewContext(expression, ctx, { timeout: 300 }));
}
function enabled(job, ctx) {
  return job.if === undefined || Boolean(value(job.if.startsWith("${{") ? job.if : "${{" + job.if + "}}", ctx));
}
function inputValues(job, ctx) {
  return Object.fromEntries(Object.entries(job.with || {}).map(([key, v]) => [key, value(v, ctx)]));
}
function publisherScope(job, ctx) {
  const inputs = inputValues(job, ctx);
  assert.equal(inputs.use_current_run, true);
  assert.notEqual(inputs.unsigned_update_test, true);
  const entry = Object.entries(inputs).find(([, v]) => v === ctx.matrix.platform);
  assert.ok(entry, `no ${ctx.matrix.platform} scope passed to the reusable publication`);
  return inputs;
}
function admittedOfficialCalls(spec, ctx) {
  return calls(spec).filter(([, caller]) => enabled(caller, ctx) && inputValues(caller, ctx).unsigned_update_test !== true);
}
for (const platform of platforms) {
  const other = platforms.find(p => p !== platform);
  const installer = workflow(platform + "-installer");
  test(`${platform} tag updates publish once when ${other} was never built or failed`, () => {
    const dispatch = context(platform, "workflow_dispatch");
    assert.deepEqual(Object.keys(installer.on.workflow_dispatch.inputs).sort(), (platform === "windows"
      ? ["git_ref", "publish_from_version", "publish_run_id", "version"] : ["enable_updates","git_ref","signing_mode","enable_unsigned_update_test","source_build_run_id","test_version","test_round"]).sort());
    const manual = admittedOfficialCalls(installer, dispatch);
    if (platform === "windows") {
      assert.equal(manual.length, 0, "an ordinary Windows dispatch cannot reach the dedicated v3 publisher");
    } else {
      assert.equal(manual.length, 1, "enabled macOS installer dispatch must reach its own publisher");
      const [, caller] = manual[0];
      publisherScope(caller, dispatch);
      assert.ok(needs(caller).length > 0 && needs(caller).every(n => n in installer.jobs && !n.includes(other)));
      dispatch.inputs.enable_updates = false;
      assert.equal(admittedOfficialCalls(installer, dispatch).length, 0);
    }

    const release = workflow("desktop-release");
    for (const result of ["skipped","failure"]) {
      const tag = context(platform, "push");
      tag.needs[platform] = { result: "success" }; tag.needs[other] = { result };
      const direct = calls(release).filter(([, j]) => needs(j).includes(platform) && !needs(j).includes(other) && enabled(j, tag));
      const nested = admittedOfficialCalls(installer, tag);
      assert.equal(direct.length + nested.length, 1, `tag must publish ${platform} once with ${other} ${result}`);
      publisherScope((direct[0] || nested[0])[1], tag);
      assert.equal(calls(release).some(([, j]) => needs(j).includes(platform) && needs(j).includes(other)), false,
        "a second joint publisher can overwrite or block an independently admitted release");
    }
  });

  test(`${platform} publisher consumes only this run's platform artifacts and successful native evidence`, () => {
    const spec = workflow("desktop-update-publish");
    const event = platform === "windows" ? "push" : "workflow_dispatch";
    const ctx = context(platform, event);
    const caller = platform === "windows" ? workflow("desktop-release").jobs.publish_windows_update
      : admittedOfficialCalls(installer, ctx)[0][1];
    ctx.inputs = calledInputs(spec, caller, ctx);
    const verify = spec.jobs.verify, publish = spec.jobs.publish;
    const matrix = value(verify.strategy.matrix.platform, ctx);
    assert.deepEqual(Array.from(matrix), [platform]);
    assert.match(value(verify["runs-on"], ctx), platform === "windows" ? /^windows-/ : /^macos-/);
    const downloads = job => job.steps.filter(s => s.uses?.startsWith("actions/download-artifact@") && enabled(s, ctx));
    assert.deepEqual(downloads(verify).map(s => value(s.with.name, ctx)), [`desktop-update-${platform}-81`]);
    assert.ok(verify.steps.some(s => enabled(s, ctx) && s.run?.includes("verify-update-ci-pairs.py")));
    const nativeReport = verify.steps.find(s => enabled(s, ctx) && s.uses?.startsWith("actions/upload-artifact@"));
    assert.equal(value(nativeReport.with.name, ctx), `desktop-format-evidence-${platform}-81`);
    assert.ok(enabled(publish, ctx));
    assert.deepEqual(downloads(publish).map(s => value(s.with.name, ctx)).sort(),
      [`desktop-update-${platform}-81`, `desktop-format-evidence-${platform}-81`].sort());
    assert.ok(publish.steps.some(s => enabled(s, ctx) && s.run?.includes("publish-desktop-update.py") && s.run.includes("--expected-policy-sha256")));
    const failed = context(platform, event, "failure"); failed.inputs = ctx.inputs;
    assert.equal(enabled(publish, failed), false, "failed native evidence must not publish");
  });
}

// GitHub passes declared workflow_call inputs across the reusable workflow boundary.
function calledInputs(spec, caller, dispatch) {
  const supplied = inputValues(caller, dispatch);
  const declared = spec.on.workflow_call.inputs;
  for (const key of Object.keys(supplied)) assert.ok(key in declared, "undeclared publication input " + key);
  return Object.fromEntries(Object.entries(declared).map(([key, input]) =>
    [key, supplied[key] ?? input.default ?? (input.type === "boolean" ? false : "")]));
}

function v3Publication(run = "46566043282", source = "0.5.406") {
  const spec = workflow("desktop-update-publish");
  const caller = workflow("windows-installer").jobs["publish-windows-v3"];
  const ctx = context("windows", "workflow_dispatch");
  Object.assign(ctx.inputs, { version: "", git_ref: "", publish_run_id: run, publish_from_version: source });
  Object.assign(ctx.github, { repository: "sunjh2222/LazyMind", ref: "refs/heads/feat-v05-1019", ref_name: "feat-v05-1019", token: "fixture-token" });
  ctx.inputs = calledInputs(spec, caller, ctx);
  return { spec, ctx };
}

test("Windows v3 publication requires the successful build, signature job and both installer checks", { skip: process.platform === "win32" }, () => {
  const { spec, ctx } = v3Publication();
  const check = spec.jobs.verify.steps.find(step => step.run?.includes("Build signed Windows v3 installer"));
  assert.ok(check);
  const run = {
    conclusion: "success", event: "workflow_dispatch", path: ".github/workflows/windows-installer.yml",
    head_repository: { full_name: ctx.github.repository }, repository: { full_name: ctx.github.repository },
  };
  const name = "Install, verify, and uninstall";
  const jobs = ["Build signed Windows v3 installer", `${name} (windows-2022)`, `${name} (windows-2025)`]
    .map(name => ({ name, conclusion: "success" }));
  const gh = `gh() {
    [[ "$1" == api && "$3" == --jq && $# -eq 4 ]] || return 90
    case "$2" in
      "repos/$GITHUB_REPOSITORY/actions/runs/46566043282") jq "$4" <<< "$RUN_JSON" ;;
      "repos/$GITHUB_REPOSITORY/actions/runs/46566043282/jobs?per_page=100") jq "$4" <<< "$JOBS_JSON" ;;
      *) return 91 ;;
    esac
  }`;
  for (const [label, change, checkedJobs, inputs, expected = false] of [
    ["verified run with bare path", {}, jobs, {}, true],
    ["verified run with ref-qualified path", { path: `${run.path}@feat-v05-1019` }, jobs, {}, true],
    ["unsuccessful run", { conclusion: "failure" }, jobs, {}],
    ["wrong workflow", { path: ".github/workflows/other.yml" }, jobs, {}],
    ["push run", { event: "push" }, jobs, {}],
    ["foreign build", { head_repository: { full_name: "someone/LazyMind" } }, jobs, {}],
    ["failed manifest sign", {}, jobs.map(job => job === jobs[0] ? { ...job, conclusion: "failure" } : job), {}],
    ["missing Windows 2022", {}, [jobs[0], jobs[2]], {}],
    ["missing Windows 2025", {}, jobs.slice(0, 2), {}],
    ["missing predecessor", {}, jobs, { windows_v3_from_version: "" }],
  ]) {
    const config = { ...ctx, inputs: { ...ctx.inputs, ...inputs } };
    const env = { PATH: process.env.PATH, GITHUB_REPOSITORY: ctx.github.repository,
      RUN_JSON: JSON.stringify({ ...run, ...change }), JOBS_JSON: JSON.stringify({ jobs: checkedJobs }) };
    for (const [key, setting] of Object.entries(check.env)) env[key] = String(value(setting, config));
    const result = spawnSync("bash", ["-euc", `${gh}\n${check.run}`], { env, encoding: "utf8" });
    assert.equal(result.error, undefined, label);
    assert.equal(result.status === 0, expected, `${label}: ${result.stderr}`);
  }
});

test("Windows v3 uses the chosen build artifacts and this run's native evidence in the QA environment", () => {
  const { spec, ctx } = v3Publication();
  const { verify, publish, plan_installed_upgrade: plan, test_installed_upgrade: smoke } = spec.jobs;
  assert.ok(enabled(verify, ctx));
  assert.deepEqual(Array.from(value(verify.strategy.matrix.platform, ctx)), ["windows"]);
  assert.match(value(verify["runs-on"], ctx), /^windows-/);
  const checks = verify.steps.find(step => step.run?.includes("Build signed Windows v3 installer"));
  for (const job of [verify, publish]) {
    const artifacts = job.steps.filter(step => step.uses?.startsWith("actions/download-artifact@") && enabled(step, ctx));
    const crossRun = artifacts.filter(step => step.with["run-id"]);
    assert.deepEqual(crossRun.map(step => value(step.with.name, ctx)).sort(), ["desktop-update-windows-46566043282", "windows-rag-publication"]);
    for (const step of crossRun) {
      assert.equal(value(step.with["run-id"], ctx), "46566043282");
      assert.equal(value(step.with["github-token"], ctx), ctx.github.token);
      assert.equal(step.with["digest-mismatch"], "error");
      if (job === verify) assert.ok(verify.steps.indexOf(checks) < verify.steps.indexOf(step));
    }
    const native = artifacts.filter(step => !step.with["run-id"]).map(step => value(step.with.name, ctx));
    assert.deepEqual(native, job === verify ? [] : ["desktop-format-evidence-windows-81"]);
  }
  const compatibility = verify.steps.find(step => step.run?.includes("verify-update-ci-pairs.py"));
  assert.ok(compatibility && enabled(compatibility, ctx));
  assert.match(compatibility.run, /--windows-v3-source-version/);
  assert.match(compatibility.run, /--target-components-dir/);
  assert.equal(value(publish.environment, ctx), "desktop_updates_test");
  for (const result of ["success", "failure", "skipped"]) {
    const verification = { ...ctx, needs: { verify: { result } }, failure: () => result === "failure" };
    assert.equal(enabled(publish, verification), result === "success");
  }
  assert.deepEqual(needs(plan), ["publish"]);
  assert.equal(enabled(plan, ctx), true);
  assert.deepEqual(needs(smoke), ["plan_installed_upgrade"]);
  const postPublish = { ...ctx, needs: { plan_installed_upgrade: { outputs: { lanes: '[{"platform":"windows"}]' } } } };
  assert.equal(enabled(smoke, postPublish), true);
});

test("official Windows and macOS publications use the production environment and macOS ad-hoc uses the test environment", () => {
  const spec = workflow("desktop-update-publish");
  const windows = context("windows", "push");
  windows.inputs = calledInputs(spec, workflow("desktop-release").jobs.publish_windows_update, windows);
  assert.equal(value(spec.jobs.publish.environment, windows), "desktop_updates");

  const installer = workflow("macos-installer");
  for (const adhoc of [false, true]) {
    const dispatch = context("macos", "workflow_dispatch");
    Object.assign(dispatch.inputs, { enable_updates: !adhoc, enable_unsigned_update_test: adhoc });
    const selected = calls(installer).filter(([, job]) => enabled(job, dispatch));
    assert.equal(selected.length, 1);
    dispatch.inputs = calledInputs(spec, selected[0][1], dispatch);
    assert.equal(value(spec.jobs.publish.environment, dispatch), adhoc ? "desktop_updates_test" : "desktop_updates");
  }
});

function platformRun(platform) {
  const spec = workflow("desktop-update-publish");
  const ctx = context(platform, "push");
  ctx.inputs = calledInputs(spec, workflow("desktop-release").jobs[`publish_${platform}_update`], ctx);
  ctx.vars.LAZYMIND_UPDATE_MODELSCOPE_REPO = "fixture/updates";
  ctx.vars.LAZYMIND_UPDATE_POLICY_KEY_ID = "fixture";
  ctx.vars.LAZYMIND_WINDOWS_POLICY_UPDATE_KEY_ID = "windows fixture";
  ctx.secrets = { LAZYMIND_UPDATE_POLICY_PRIVATE_KEY: "fixture key", WINDOWS_POLICY_UPDATE_PRIVATE_KEY: "windows fixture key",
    MODELSCOPE_UPDATE_TOKEN: "fixture token" };
  return { job: spec.jobs.publish, ctx };
}

function publicationBoundary(dir, platform) {
  // The shell, cmp, paths and step ordering are real. The external tools assert
  // their inputs at the boundary; the Python companion runs the actual signer and transport.
  return `uv() {
    local current="" history="" evidence="" output="" policy="" expected="" tool=""
    until [[ "$1" == desktop/scripts/*.py ]]; do shift; done
    tool="$1"; shift
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --current|--directory) current="$2";; --history) history="$2";; --evidence) evidence="$2";;
        --output-dir) output="$2";; --policy) policy="$2";; --expected-policy-sha256) expected="$2";;
        --repo|--validator|--config|--platform) ;; *) return 90;;
      esac
      shift 2
    done
    if [[ "$tool" == */prepare-update-ci-plan.py ]]; then
      [[ -n "$history" && -n "$evidence" && -d "$current" && -f "$history/$LANE/origin/release.json" &&
         -f "$evidence/$LANE/report.json" ]] || return 91
      [[ "$(find "$current" -name release.json | wc -l)" -eq 1 ]] || return 92
      mkdir -p "$output/records"; echo "$PUBLIC_SHA" > "$output/expected-policy-sha256"
      touch "$output/previous-envelope.json" "$output/plan.json" "$RUNNER_TEMP/planned"
    elif [[ "$tool" == */publish-desktop-update.py ]]; then
      [[ "$expected" == "$PUBLIC_SHA" && -f "$policy" && -f "$RUNNER_TEMP/signed" ]] || return 93
      touch "$RUNNER_TEMP/uploaded"
    else return 94; fi
  }
  function ${dir}/update-publisher() {
    [[ "$1" == sign && -f "$RUNNER_TEMP/planned" ]]; shift
    local records="" plan="" previous=""
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --records) records="$2";; --plan) plan="$2";; --previous-envelope) previous="$2";;
        --output|--config-output) touch "$2";; --key-id|--key-file) ;; *) return 95;;
      esac
      shift 2
    done
    [[ -d "$records" && -f "$plan" && -f "$previous" ]] || return 96
    touch "$RUNNER_TEMP/signed"
  }
  export LANE=${platform}`;
}
for (const platform of platforms) {
  for (const stale of [false, true]) {
    test(`${platform} ${stale ? "stale" : "matching"} evidence passes through its own plan, comparison and publication steps`, { skip: process.platform === "win32" }, t => {
      const { job, ctx } = platformRun(platform);
      const dir = fs.mkdtempSync("/tmp/lm-platform-shell-");
      t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
      ctx.runner = { temp: dir };
      const digest = "a".repeat(64), requests = [];
      let failedStep;
      const write = (folder, relative, data) => {
        const file = path.join(dir, folder, relative);
        fs.mkdirSync(path.dirname(file), { recursive: true });
        fs.writeFileSync(file, data);
      };
      for (const step of job.steps) {
        if (!enabled(step, ctx)) continue;
        if (step.uses?.startsWith("actions/download-artifact@")) {
          const name = value(step.with.name, ctx), dest = value(step.with.path, ctx);
          requests.push(name);
          if (name === `desktop-update-${platform}-81`) write(dest, "target/release.json", "{}");
          else if (name === `desktop-format-evidence-${platform}-81`) {
            write(dest, `${platform}-policy-sha256`, (stale ? "b".repeat(64) : digest) + "\n");
            write(dest, `records/${platform}/origin/release.json`, "{}");
            write(dest, `evidence/${platform}/report.json`, "{}");
          } else assert.fail("single-platform publication requested " + name);
        }
        if (!step.run || !["prepare-update-ci-plan.py", "update-publisher\" sign", "publish-desktop-update.py"].some(s => step.run.includes(s))) continue;
        const env = { PATH: process.env.PATH, HOME: dir, RUNNER_TEMP: dir, PUBLIC_SHA: digest };
        for (const [k, setting] of Object.entries(step.env || {})) env[k] = String(value(setting, ctx));
        const call = spawnSync("/bin/bash", ["-euc", publicationBoundary(dir, platform) + "\n" + step.run], { env, cwd: dir, encoding: "utf8" });
        if (call.status !== 0) { failedStep = step; break; }
      }
      assert.deepEqual(requests.sort(), [`desktop-update-${platform}-81`, `desktop-format-evidence-${platform}-81`].sort());
      // Even the stale case must reach planning with valid source/evidence inputs.
      assert.ok(fs.existsSync(path.join(dir, "planned")));
      if (stale) assert.ok(failedStep?.run.includes("cmp"), "stale native policy digest reached signing");
      else assert.equal(failedStep, undefined, failedStep?.name);
      assert.equal(fs.existsSync(path.join(dir, "signed")), !stale);
      assert.equal(fs.existsSync(path.join(dir, "uploaded")), !stale);
    });
  }
}
test("two successful same-run platform publications archive their policies under distinct artifact names", () => {
  const names = platforms.map(platform => {
    const { job, ctx } = platformRun(platform);
    const save = job.steps.find(s => s.uses?.startsWith("actions/upload-artifact@") && enabled(s, ctx) &&
      s.with.path?.includes("update-policy.json"));
    assert.ok(save);
    const name = value(save.with.name, ctx);
    assert.ok(name.includes(platform) && name.includes("81"), name);
    return name;
  });
  assert.notEqual(names[0], names[1]);
});
