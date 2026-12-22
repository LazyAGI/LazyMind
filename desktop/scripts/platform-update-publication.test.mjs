import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import vm from "node:vm";
import { fileURLToPath } from "node:url";
import { prepareUpdateBuildConfig } from "./prepare-update-build-config.mjs";

const root = fileURLToPath(new URL("../../", import.meta.url));
const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const load = file => yaml.load(fs.readFileSync(path.resolve(root, file), "utf8"));
const workflow = name => load(`.github/workflows/${name}.yml`);
const platforms = ["macos", "windows"];
const publisher = "./.github/workflows/desktop-update-publish.yml";
const calls = spec => Object.entries(spec.jobs).filter(([, j]) => j.uses === publisher);
const needs = job => [job.needs ?? []].flat();
for (const platform of platforms) {
  test(`${platform} branch packages follow the manifest release line and reuse their version on retry`, t => {
    const job = workflow(platform + "-installer").jobs[`build-${platform}-installer`];
    const step = job.steps.find(s => s.id === "branch_version");
    assert.ok(step, "the ordinary installer must assign a branch version");
    assert.equal(step.if, "steps.release.outputs.is_tag != 'true'");
    const tagDetection = job.steps.findIndex(s => s.id === "release");
    const tagVersion = job.steps.findIndex(s => s.id === "version");
    assert.ok(tagDetection >= 0 && tagDetection < job.steps.indexOf(step) && job.steps.indexOf(step) < tagVersion);
    const fixture = fs.mkdtempSync(path.join(os.tmpdir(), "lm-branch-version-"));
    t.after(() => fs.rmSync(fixture, { recursive: true, force: true }));
    const cwd = path.join(fixture, step["working-directory"]);
    const scripts = path.join(fixture, "desktop", "scripts");
    fs.mkdirSync(cwd, { recursive: true });
    fs.mkdirSync(scripts, { recursive: true });
    fs.copyFileSync(path.join(root, "desktop", "scripts", "resolve-release-version.mjs"), path.join(scripts, "resolve-release-version.mjs"));
    const manifest = path.join(cwd, "package.json");
    function build(ref, run, attempt, version, override = "") {
      fs.writeFileSync(manifest, JSON.stringify({ name: "fixture", version }));
      return spawnSync("bash", ["-euc", step.run], { cwd, encoding: "utf8",
        env: { ...process.env, GITHUB_REF: `refs/heads/${ref}`, GITHUB_RUN_NUMBER: run, GITHUB_RUN_ATTEMPT: attempt,
          INSTALLER_SOURCE_OVERRIDE: override } });
    }
    for (const [ref, run, attempt, version, expected] of [
      ["feat-a", "81", "1", "0.6.0", "0.6.81"],
      ["feat-b", "82", "1", "0.6.1-alpha.3", "0.6.82"],
      ["feat-b", "82", "2", "0.6.1-alpha.3", "0.6.82"],
      ["feat-b", "83", "1", "0.7.0-rc.1", "0.7.83"],
      ["feat-b", "84", "1", "1.0.0+build.4", "1.0.84"],
      ["feat-b", "65535", "1", "1.0.0", "1.0.65535"],
    ]) {
      const result = build(ref, run, attempt, version);
      assert.equal(result.status, 0, result.stderr);
      assert.equal(JSON.parse(fs.readFileSync(manifest)).version, expected);
    }
    for (const [run, version] of [["65536", "1.0.0"], ["0", "1.0.0"], ["abc", "1.0.0"], ["81", "latest"]]) {
      const result = build("feat-b", run, "1", version);
      assert.notEqual(result.status, 0);
      assert.equal(JSON.parse(fs.readFileSync(manifest)).version, version);
    }

    const workflowScripts = path.join(fixture, ".ci-version", "desktop", "scripts");
    fs.mkdirSync(workflowScripts, { recursive: true });
    fs.copyFileSync(path.join(scripts, "resolve-release-version.mjs"), path.join(workflowScripts, "resolve-release-version.mjs"));
    fs.writeFileSync(path.join(scripts, "resolve-release-version.mjs"), 'throw new Error("Old checkout does not support --run-number");\n');
    const oldCheckout = build("stable-0.6", "81", "2", "0.6.0", "stable-0.6");
    assert.equal(oldCheckout.status, 0, oldCheckout.stderr);
    assert.equal(JSON.parse(fs.readFileSync(manifest)).version, "0.6.81");
  });

  test(`${platform} installer pins the first successful checkout across retries`, t => {
    const installer = workflow(platform + "-installer");
    const build = installer.jobs[`build-${platform}-installer`];
    const steps = build.steps;
    const checkout = steps.find(s => s.id === "checkout");
    const lookup = steps.find(s => s.id === "source_record");
    const restore = steps.find(s => s.name === "Restore the original alternate checkout");
    const record = steps.find(s => s.name === "Save the alternate checkout for retries");
    const resolver = steps.find(s => s.name === "Checkout the workflow version resolver for an alternate source");
    assert.ok(steps.indexOf(restore) < steps.indexOf(checkout) && steps.indexOf(checkout) < steps.indexOf(record));
    assert.equal(restore.with["digest-mismatch"], "error");
    assert.notEqual(restore["continue-on-error"], true);
    const ctx = completedInstaller(platform, "branch", "feat-a");
    ctx.github.workflow_sha = "e".repeat(40);
    ctx.steps.pinned_source = { outputs: {} };
    ctx.steps.source_record = { outputs: {} };
    ctx.steps.release = { outputs: { is_tag: "false" } };
    const select = ref => {
      ctx.inputs.git_ref = ref;
      ctx.env = { INSTALLER_SOURCE_OVERRIDE: value(installer.env.INSTALLER_SOURCE_OVERRIDE.trim(), ctx) };
      return value(checkout.with.ref, ctx);
    };
    ctx.github.run_attempt = "1";
    for (const ref of ["", ctx.github.ref, ctx.github.ref_name, ctx.github.sha]) {
      assert.equal(select(ref), ctx.github.sha);
      assert.equal(enabled(record, ctx), false);
    }
    assert.equal(select("stable-0.6"), "stable-0.6");
    ctx.steps.source_record.outputs.action = "record";
    assert.equal(enabled(record, ctx), true);
    assert.equal(enabled(restore, ctx), false);
    assert.equal(enabled(resolver, ctx), true);
    assert.equal(value(resolver.with.ref, ctx), ctx.github.workflow_sha);
    assert.equal(value(restore.with.name, ctx), value(record.with.name, ctx));
    ctx.github.run_attempt = "2";
    ctx.steps.pinned_source.outputs.commit = "b".repeat(40);
    ctx.steps.source_record.outputs.action = "restore";
    assert.equal(select("stable-0.6"), "b".repeat(40));
    assert.equal(enabled(record, ctx), false);
    assert.equal(enabled(restore, ctx), true);

    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "lm-branch-source-"));
    t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
    const output = path.join(cwd, "output");
    const mock = `gh() {
      case "$*" in
        "api --method GET repos/fixture/LazyMind/actions/runs/81/artifacts -f name=${platform}-installer-source-81 --jq .total_count")
          if [[ "$MOCK_ARTIFACT_COUNT" == error ]]; then return 88; fi
          echo "$MOCK_ARTIFACT_COUNT" ;;
        "api --method GET --paginate --slurp repos/fixture/LazyMind/actions/runs/81/jobs -f filter=all -F per_page=100")
          if [[ "$MOCK_JOBS" == error ]]; then return 88; fi
          echo "$MOCK_JOBS" ;;
        *) return 92 ;;
      esac
    }`;
    const jobHistory = (jobs) => JSON.stringify(jobs.map(job => ({ jobs: [job] })));
    const saved = { name: record.name, conclusion: "success" };
    const notSaved = jobHistory([{ name: build.name, steps: [{ ...saved, conclusion: "skipped" }] },
      { name: platform === "macos" ? "Build Windows x64 installer" : "Build macOS arm64 DMG", steps: [saved] }]);
    const removed = jobHistory([{ name: build.name, steps: null }, { name: `Caller / ${build.name}`, steps: [saved] }]);
    for (const [ref, attempt, count, jobs, expected, error] of [
      ["stable-0.6", "1", "error", "error", "record"],
      ["stable-0.6", "2", "0", notSaved, "record"],
      ["stable-0.6", "3", "1", "error", "restore"],
      ["stable-0.6", "2", "0", removed, null, /checkout record is missing/i],
      ["stable-0.6", "2", "0", "error", null],
      ["stable-0.6", "2", "error", "error", null],
      ["stable-0.6", "2", "2", "error", null],
      ["c".repeat(40), "2", "error", "error", "fixed"],
    ]) {
      fs.rmSync(output, { force: true });
      const result = spawnSync("bash", ["-euc", mock + "\n" + lookup.run], { cwd, encoding: "utf8",
        env: { ...process.env, GITHUB_RUN_ATTEMPT: attempt, GITHUB_RUN_ID: "81", GITHUB_REPOSITORY: "fixture/LazyMind",
          GITHUB_OUTPUT: output, INSTALLER_SOURCE_OVERRIDE: ref, ARTIFACT_NAME: `${platform}-installer-source-81`,
          MOCK_ARTIFACT_COUNT: count, MOCK_JOBS: jobs } });
      if (expected) {
        assert.equal(result.status, 0, result.stderr);
        assert.equal(fs.readFileSync(output, "utf8"), `action=${expected}\n`);
      } else {
        assert.notEqual(result.status, 0);
        assert.equal(fs.existsSync(output), false);
        if (error) assert.match(result.stdout + result.stderr, error);
      }
    }
  });
}
test("Windows installer checkout can read Actions records with its build token", () => {
  const installer = workflow("windows-installer");
  const build = installer.jobs["build-windows-installer"];
  assert.deepEqual(build.permissions, { contents: "read", actions: "read" });
  const caller = workflow("desktop-release").jobs.windows;
  assert.equal(caller.permissions.actions, "read");
});
function context(platform, event, result = "success") {
  const tag = event === "push";
  return { steps: { existing_branch: { outputs: {} } }, inputs: { platform, enable_updates: true, unsigned_update_test: false },
    github: { event_name: event, ref: tag ? "refs/tags/v1.2.0" : "refs/heads/test",
      ref_name: tag ? "v1.2.0" : "test", ref_type: tag ? "tag" : "branch", ref_protected: tag, run_id: "81", run_attempt: "2", sha: "a".repeat(40) },
    vars: { LAZYMIND_DESKTOP_UPDATES_ENABLED: "true", LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED: "true",
      LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: JSON.stringify({ mode: "windows-policy" }) },
    matrix: { platform }, needs: { verify: { result: platform === "macos" && result === "success" ? "skipped" : result } }, cancelled: () => false, failure: () => result === "failure",
    success: () => result === "success", always: () => true, fromJSON: JSON.parse, toJSON: JSON.stringify,
    contains: (value, element) => value.includes(element),
    startsWith: (value, prefix) => value.startsWith(prefix),
    format: (template, ...args) => template.replace(/\{(\d+)\}/g, (_, i) => args[i]) };
}
function value(s, ctx) {
  if (typeof s !== "string") return s;
  const sole = /^\$\{\{\s*([\s\S]*?)\s*\}\}$/.exec(s);
  if (sole) return vm.runInNewContext(sole[1].replace(/\b(needs|jobs)\.([\w]+(?:-[\w]+)+)/g, '$1["$2"]'), ctx, { timeout: 300 });
  return s.replace(/\$\{\{\s*(.*?)\s*\}\}/g, (_, expression) => vm.runInNewContext(expression, ctx, { timeout: 300 }));
}
function enabled(job, ctx) {
  return job.if === undefined || Boolean(value(job.if.startsWith("${{") ? job.if : "${{" + job.if + "}}", ctx));
}
function ready(job, ctx) {
  const hasStatusCheck = /\b(?:always|cancelled|failure|success)\s*\(/.test(job.if ?? "");
  const results = needs(job).map(name => ctx.needs[name]?.result);
  const success = () => results.every(result => result === "success");
  const failure = () => results.includes("failure");
  const cancelled = () => results.includes("cancelled");
  return (hasStatusCheck || success()) && enabled(job, { ...ctx, success, failure, cancelled });
}
test("macOS builds an ordinary installer for an explicit older ref without update support", () => {
  const jobs = workflow("macos-installer").jobs;
  const build = jobs["build-macos-installer"];
  const ctx = completedInstaller("macos", "branch", "current");
  ctx.inputs.git_ref = "older-commit";
  ctx.hashFiles = () => "";
  assert.equal(enabled(build.steps.find(s => s.id === "update_config"), ctx), false);
  ctx.steps.update_config = { outcome: "skipped" };
  ctx.steps.zip_notarization = { outputs: { status: "Accepted" } };
  for (const name of ["Prepare immutable update artifacts", "Upload immutable update artifacts"]) {
    assert.equal(enabled(build.steps.find(s => s.name === name), ctx), false);
  }
  ctx.needs.installer_ready.outputs.update_config_result = value(build.steps.find(s => s.id === "handoff").env.CONFIG_RESULT, ctx);
  assert.equal(enabled(jobs.native_evidence_ready, ctx), false);
  assert.equal(enabled(jobs.publish_macos_update, ctx), false);
  assert.equal(enabled(build.steps.find(s => s.name === "Build app ZIP"), ctx), true);
  ctx.inputs.git_ref = "";
  assert.equal(enabled(build.steps.find(s => s.id === "update_config"), ctx), true);
});
function inputValues(job, ctx) {
  return Object.fromEntries(Object.entries(job.with || {}).map(([key, v]) => [key, value(v, ctx)]));
}
function publisherScope(job, ctx) {
  const inputs = inputValues(job, ctx);
  assert.notEqual(inputs.unsigned_update_test, true);
  const entry = Object.entries(inputs).find(([, v]) => v === ctx.matrix.platform);
  assert.ok(entry, `no ${ctx.matrix.platform} scope passed to the reusable publication`);
  return inputs;
}
function admittedOfficialCalls(spec, ctx) {
  return calls(spec).filter(([, caller]) => enabled(caller, ctx) && inputValues(caller, ctx).unsigned_update_test !== true);
}
function manualTagRelease(platform, publish) {
  const run = completedInstaller(platform, "tag", "v1.2.0");
  run.github.event_name = "workflow_dispatch";
  run.inputs.publish = publish;
  return run;
}

test("tag release only offers a manual, unchecked publish switch", () => {
  const release = workflow("desktop-release");
  assert.deepEqual(release.on.push.tags, ["v*"]);
  const input = release.on.workflow_dispatch?.inputs?.publish;
  assert.equal(input?.type, "boolean");
  assert.equal(input?.default, false);
});

for (const [label, event, selected, protectedRef, tagRef, published] of [
    ["push", "push", undefined, true, true, false],
    ["push with a publish value", "push", true, true, true, false],
    ["manual default", "workflow_dispatch", undefined, true, true, false],
    ["manual build only", "workflow_dispatch", false, true, true, false],
    ["manual publish", "workflow_dispatch", true, true, true, true],
    ["unprotected tag", "workflow_dispatch", true, false, true, false],
    ["manual branch", "workflow_dispatch", true, true, false, false],
]) {
  test(`tag release gate handles ${label}`, () => {
    const release = workflow("desktop-release");
    for (const platform of platforms) {
      const run = manualTagRelease(platform, selected);
      run.github.event_name = event;
      run.github.ref_protected = protectedRef;
      for (const installerPlatform of platforms) {
        run.needs[installerPlatform] ??= { result: "success" };
        run.needs[installerPlatform].outputs ??= { publication_metadata: "success" };
      }
      if (!tagRef) Object.assign(run.github, { ref: "refs/heads/main", ref_type: "branch", ref_name: "main" });
      for (const job of [...calls(release).map(([, job]) => job), release.jobs.release]) {
        assert.equal(ready(job, run), published, `${label}: ${job.name}`);
        assert.ok(needs(job).length, `${job.name} must wait for installer acceptance`);
      }
      const build = release.jobs[platform];
      assert.equal(enabled(build, run), tagRef && protectedRef, `${label}: admit only a protected tag build`);
      if (!tagRef || !protectedRef) continue;
      const installer = workflow(platform + "-installer");
      run.inputs = calledInputs(installer, build, run);
      assert.equal(run.inputs.git_ref, run.github.ref, `${label}: use the triggering tag`);
      assert.equal(run.inputs.enable_updates, true, `${label}: retain the official update configuration`);
      const jobs = installer.jobs;
      assert.equal(enabled(jobs["build-" + platform + "-installer"], run), true);
      const buildSteps = jobs["build-" + platform + "-installer"].steps;
      if (platform === "macos") {
        run.hashFiles = () => "fixture-hash";
        const verify = value(buildSteps.find(step => step.id === "handoff").env.VERIFY, run);
        run.needs["build-macos-installer"].outputs.verify_publication = String(verify);
        assert.equal(enabled(jobs.native_evidence_ready, run), published, `${label}: skip historical verification on a test-only build`);
      } else {
        run.env = { LAZYMIND_WINDOWS_UPDATE_ENABLED: String(value(installer.env.LAZYMIND_WINDOWS_UPDATE_ENABLED, run)) };
      }
      assert.equal(enabled(buildSteps.find(step => step.id === (platform === "macos" ? "update_config" : "publication_config")), run), true,
        `${label}: stage the same signed updater configuration when building and publishing`);
      const installerArtifact = buildSteps.find(step =>
        step.name === (platform === "macos" ? "Upload final notarized installer" : "Upload installer artifact"));
      assert.ok(installerArtifact?.uses?.startsWith("actions/upload-artifact@"), `${platform}: keep an Actions installer artifact`);
      run.steps.dmg_notarization = { outputs: { status: "Accepted" } };
      assert.equal(enabled(installerArtifact, run), true, `${label}: upload the tested installer as an Actions artifact`);
      const installerTest = platform === "macos" ? jobs["build-macos-installer"].steps.find(step => step.id === "install")
        : jobs["test-windows-installer"];
      assert.equal(enabled(installerTest, run), true, `${label}: retain installer acceptance`);
      for (const job of [jobs["mirror-" + platform + "-installer"], jobs["publish-" + platform + "-rag"]]) {
        assert.equal(ready(job, run), published, `${label}: ${job.name}`);
      }
      assert.equal(admittedOfficialCalls(installer, run).length, 0, `${label}: no second tag publisher`);
    }
  });
}

for (const platform of platforms) {
  test(`${platform} tag uploads require the current installer checks to succeed`, () => {
    const release = workflow("desktop-release");
    const installer = workflow(platform + "-installer");
    const mirror = installer.jobs["mirror-" + platform + "-installer"];
    const rag = installer.jobs["publish-" + platform + "-rag"];
    const publisher = release.jobs["publish_" + platform + "_update"];
    const check = platform === "macos" ? "build-macos-installer" : "test-windows-installer";
    for (const result of ["failure", "cancelled", "skipped"]) {
      const run = manualTagRelease(platform, true);
      for (const name of platforms) run.needs[name] ??= { result: "success" };
      Object.assign(run.needs[platform], { result });
      assert.equal(ready(publisher, run), false, `${result}: block signed update publication`);
      assert.equal(ready(release.jobs.release, run), false, `${result}: block the GitHub release draft`);
      run.inputs = calledInputs(installer, release.jobs[platform], run);
      run.needs[check].result = result;
      assert.equal(ready(mirror, run), false, `${result}: block installer mirroring`);
      assert.equal(ready(rag, run), false, `${result}: block distribution of RAG for this tag`);
    }
  });
}

for (const platform of platforms) {
  const other = platforms.find(p => p !== platform);
  const installer = workflow(platform + "-installer");
  test(`${platform} tag updates publish once when ${other} was never built or failed`, () => {
    const manualInputs = platform === "macos" ? ["artifact_only", "git_ref", "use_local_runner"] : ["artifact_only", "git_ref"];
    assert.deepEqual(Object.keys(installer.on.workflow_dispatch.inputs).sort(), manualInputs);
    assert.equal(installer.on.workflow_dispatch.inputs.git_ref.required, false);
    const verification = platform === "macos"
      ? ["installer_ready", "native_evidence_ready", "publish_macos_update"]
      : ["test-windows-installer", "publish-windows-branch"];
    assert.deepEqual(Object.keys(installer.jobs).sort(), [
      `build-${platform}-installer`, `mirror-${platform}-installer`, `publish-${platform}-rag`, ...verification,
    ].sort());
    assert.equal(calls(installer).length, 1);

    const release = workflow("desktop-release");
    for (const result of ["skipped","failure"]) {
      const tag = manualTagRelease(platform, true);
      tag.needs[platform].result = "success"; tag.needs[other] = { result };
      const direct = calls(release).filter(([, j]) => needs(j).includes(platform) && !needs(j).includes(other) && enabled(j, tag));
      const nested = admittedOfficialCalls(installer, { ...tag, inputs: calledInputs(installer, release.jobs[platform], tag) });
      assert.equal(direct.length + nested.length, 1, `tag must publish ${platform} once with ${other} ${result}`);
      assert.equal(publisherScope((direct[0] || nested[0])[1], tag).platform, platform);
      assert.equal(calls(release).some(([, j]) => needs(j).includes(platform) && needs(j).includes(other)), false,
        "a second joint publisher can overwrite or block an independently admitted release");
    }
  });

  test(`${platform} branch and tag builds end update publication after signed readback`, () => {
    const spec = workflow("desktop-update-publish");
    const manual = calls(installer)[0][1];
    const automatic = workflow("desktop-release").jobs[`publish_${platform}_update`];
    assert.equal(manual.uses, automatic.uses);
    assert.equal(inputValues(manual, completedInstaller(platform, "branch", "feat-a")).update_track, "branch");
    assert.equal(automatic.with.update_track, "tag");
    assert.equal("skip_installed_upgrade" in spec.on.workflow_call.inputs, false);
    assert.deepEqual(Object.keys(spec.jobs), ["publish"]);
    assert.doesNotMatch(JSON.stringify(installer.jobs), /run-published-upgrade-smoke/);
    const steps = spec.jobs.publish.steps;
    const verifyPlan = steps.findIndex(step => step.name === "Prepare plan from actual releases and signed history");
    const sign = steps.findIndex(step => step.name === "Assemble and sign explicit update policy");
    const readback = steps.findIndex(step => step.run?.includes("publish-desktop-update.py"));
    assert.ok(verifyPlan >= 0 && verifyPlan < sign && sign < readback);
  });

  test(`${platform} publisher consumes only this run's platform artifacts and successful native evidence`, () => {
    const spec = workflow("desktop-update-publish");
    const event = "workflow_dispatch";
    const ctx = platform === "windows" ? manualTagRelease(platform, true) : completedInstaller(platform, "branch", "feat-a");
    const caller = platform === "windows" ? workflow("desktop-release").jobs.publish_windows_update
      : calls(installer).find(([, job]) => enabled(job, ctx))[1];
    ctx.inputs = calledInputs(spec, caller, ctx);
    const publish = spec.jobs.publish;
    const artifactRun = platform === "macos" ? "81-2" : "81";
    const downloads = publish.steps.filter(step => step.uses?.startsWith("actions/download-artifact@") && enabled(step, ctx));
    const verifier = installer.jobs[platform === "macos" ? "native_evidence_ready" : "build-windows-installer"];
    const verificationSteps = verifier.steps;
    const metadata = verificationSteps.find(step => step.run?.includes("verify-update-ci-pairs.py"));
    const upload = verificationSteps.find(step => step.with?.name?.includes("desktop-format-evidence-"));
    assert.ok(metadata && upload && verificationSteps.indexOf(metadata) < verificationSteps.indexOf(upload));
    if (platform === "macos") {
      assert.ok(needs(verifier).includes("build-macos-installer"));
      assert.match(metadata.run, /--macos-metadata --core-forward/);
    } else {
      assert.match(metadata.run, /--windows-trial-app/);
      assert.match(metadata.run, /--defer-windows-format-change/);
      assert.match(metadata.run, /--core-forward/);
    }
    assert.equal(upload.with["if-no-files-found"], "error");
    assert.equal(value(upload.with.name, ctx), `desktop-format-evidence-${platform}-${artifactRun}`);
    assert.ok(enabled(publish, ctx));
    assert.deepEqual(downloads.map(step => value(step.with.name, ctx)).sort(),
      [`desktop-update-${platform}-${artifactRun}`, `desktop-format-evidence-${platform}-${artifactRun}`].sort());
    assert.ok(publish.steps.some(step => step.run?.includes("publish-desktop-update.py") &&
      step.run.includes("--release-metadata") && step.run.includes("--expected-policy-sha256")));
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

test("macOS branch and tag reruns consume exactly the successful producers' artifacts", () => {
  const installer = workflow("macos-installer");
  const spec = workflow("desktop-update-publish");
  const { native_evidence_ready: native, "publish-macos-rag": rag } = installer.jobs;
  const downloads = (job, ctx) => job.steps.filter(s => s.uses?.startsWith("actions/download-artifact@") && enabled(s, ctx))
    .map(step => {
      assert.equal(step.with["digest-mismatch"], "error");
      assert.equal(step.with["run-id"], undefined);
      assert.equal(step.with.pattern, undefined);
      return value(step.with.name, ctx);
    }).sort();
  function direct(job, ctx) {
    return { ...ctx, needs: Object.fromEntries(needs(job).map(key => [key, ctx.needs[key]])) };
  }
  for (const track of ["branch", "tag"]) {
    const release = workflow("desktop-release");
    const caller = (track === "tag" ? release : installer).jobs.publish_macos_update;
    for (const [built, verified, publishing] of [["1", "1", "2"], ["1", "2", "3"], ["3", "3", "3"]]) {
      const run = completedInstaller("macos", track, track === "tag" ? "v1.2.0" : "feat-a", built, verified);
      run.github.event_name = "workflow_dispatch";
      if (track === "tag") run.inputs.publish = true;
      const local = track === "tag" ? { ...run, inputs: calledInputs(installer, release.jobs.macos, run) } : run;
      const update = `desktop-update-macos-81-${built}`, components = `macos-rag-components-81-${built}`;
      const evidence = `desktop-format-evidence-macos-81-${verified}`;
      assert.deepEqual(downloads(native, direct(native, local)), [update, components]);
      assert.ok(native.steps.some(s => s.uses?.startsWith("actions/upload-artifact@") && value(s.with.name, direct(native, local)) === evidence));
      run.github.run_attempt = publishing;
      const dispatch = direct(caller, run);
      assert.ok(enabled(caller, dispatch));
      const ctx = { ...run, needs: {}, inputs: calledInputs(spec, caller, dispatch) };
      assert.deepEqual(downloads(spec.jobs.publish, ctx), [evidence, update]);
      assert.deepEqual(downloads(rag, direct(rag, local)), [components]);
      if (process.platform !== "win32") {
        const guard = spec.jobs.publish.steps.find(s => s.env?.BUILD_ATTEMPT && s.env?.EVIDENCE_ATTEMPT);
        assert.ok(guard && enabled(guard, ctx));
        const result = spawnSync("bash", ["-euc", guard.run], { env: { GITHUB_RUN_ATTEMPT: publishing,
          BUILD_ATTEMPT: value(guard.env.BUILD_ATTEMPT, ctx), EVIDENCE_ATTEMPT: value(guard.env.EVIDENCE_ATTEMPT, ctx) } });
        assert.equal(result.status, 0, result.stderr);
      }
      const save = spec.jobs.publish.steps.find(s => s.name === "Save public publication records");
      assert.equal(value(save.with.name, ctx), `desktop-update-policy-macos-81-${publishing}`);
    }
  }
});

function completedInstaller(platform, track, ref, buildAttempt = "2", evidenceAttempt = buildAttempt) {
  const installer = workflow(platform + "-installer");
  const dispatch = context(platform, track === "tag" ? "push" : "workflow_dispatch");
  dispatch.inputs = track === "tag" ? {} : Object.fromEntries(Object.entries(installer.on.workflow_dispatch.inputs)
    .map(([k, input]) => [k, input.default ?? (input.type === "boolean" ? false : "")]));
  Object.assign(dispatch.github, { ref_name: ref, ref: `refs/${track === "tag" ? "tags" : "heads"}/${ref}`,
    repository: "fixture/LazyMind", repository_owner: "fixture", actor: "fixture", triggering_actor: "fixture" });
  dispatch.github.run_attempt = buildAttempt;
  const build = `build-${platform}-installer`, smoke = `test-${platform}-installer`;
  const releaseTag = track === "tag" ? ref : "";
  const steps = { update_config: { outcome: "success" }, release: { outputs: { tag: releaseTag, release_tag: releaseTag, is_tag: String(!!releaseTag),
    official_release: String(!!releaseTag) } }, test_artifact: { outputs: { available: "true", name: "LazyMind-fixture.dmg" } },
    checkout: { outputs: { commit: dispatch.github.sha } }, native_rag: { outcome: "success", outputs: { catalog_sha256: "c".repeat(64) } },
    upload_publication_metadata: { outcome: "success" } };
  Object.assign(dispatch.steps, steps);
  const outputs = {};
  for (const [key, expr] of Object.entries(installer.jobs[build].outputs))
    if (["release_tag", "source_sha", "is_release", "installer_available", "official_release", "update_track", "update_config_result", "publication_metadata", "build_attempt"].includes(key))
      outputs[key] = value(expr, dispatch);
  dispatch.needs[build] = { result: "success", outputs };
  if (platform === "macos") {
    const record = { ...outputs, installer_artifact_name: steps.test_artifact.outputs.name, source_sha: dispatch.github.sha,
      verified_component_catalog: steps.native_rag.outputs.catalog_sha256 };
    const received = { ...dispatch, steps: { handoff: { outputs: { record: JSON.stringify(record) } } } };
    dispatch.needs.installer_ready = { result: "success", outputs: Object.fromEntries(
      Object.entries(installer.jobs.installer_ready.outputs).map(([key, expr]) => [key, value(expr, received)])) };
    dispatch.github.run_attempt = evidenceAttempt;
    const native = installer.jobs.native_evidence_ready;
    const direct = { ...dispatch, needs: Object.fromEntries(needs(native).map(key => [key, dispatch.needs[key]])) };
    dispatch.needs.native_evidence_ready = { result: "success", outputs: Object.fromEntries(
      Object.entries(native.outputs ?? {}).map(([key, expr]) => [key, value(expr, direct)])) };
  } else {
    dispatch.needs[smoke] = { result: "success" };
  }
  const callOutputs = {};
  for (const [key, declaration] of Object.entries(installer.on.workflow_call.outputs))
    if (["official_release", "release_tag", "update_track", "publication_metadata", "build_attempt", "evidence_attempt"].includes(key))
      callOutputs[key] = value(declaration.value, { jobs: dispatch.needs });
  dispatch.needs[platform] = { result: "success", outputs: callOutputs };
  return dispatch;
}

test("artifact-only Windows dispatch tests and mirrors the installer without publishing updates", () => {
  const wf = workflow("windows-installer");
  const mode = wf.on.workflow_dispatch.inputs.artifact_only;
  assert.equal(mode?.type, "boolean");
  assert.equal(mode.default, false);
  assert.equal(wf.on.workflow_call.inputs.artifact_only, undefined);
  const ctx = completedInstaller("windows", "branch", "feat-a");
  const build = wf.jobs["build-windows-installer"];
  const ordinary = build.steps.find(s => s.name === "Build Windows installer");
  const signing = build.steps.find(s => s.name === "Sign the final Windows installed manifest");
  const packaging = build.steps.find(s => s.name === "Package the sealed Windows policy NSIS installer");
  assert.ok(ordinary && signing && packaging);
  assert.equal(build.steps.some(s => s.name === "Verify Windows delta stage directory publication"), false);
  const updateSteps = ["Prepare immutable update artifacts", "Upload immutable update artifacts"];
  const groups = [];
  for (const selected of [false, true]) {
    ctx.inputs.artifact_only = selected;
    const updateEnabled = String(value(wf.env.LAZYMIND_WINDOWS_UPDATE_ENABLED, ctx));
    ctx.env = { LAZYMIND_WINDOWS_UPDATE_ENABLED: updateEnabled,
      LAZYMIND_UPDATE_BUILD_CONFIG_JSON: '{"mode":"windows-policy"}' };
    ctx.needs["build-windows-installer"].outputs.update_enabled = updateEnabled;
    ctx.matrix.host = "ms";
    groups.push(value(wf.concurrency.group, ctx));
    assert.equal(enabled(ordinary, ctx), selected);
    for (const step of [signing, packaging, ...updateSteps.map(name => build.steps.find(s => s.name === name))]) {
      assert.equal(enabled(step, ctx), !selected, step.name);
    }
    for (const step of [build, build.steps.find(s => s.id === "upload")]) {
      assert.equal(enabled(step, ctx), true);
    }
    for (const name of ["test-windows-installer", "mirror-windows-installer", "publish-windows-rag"]) {
      assert.equal(enabled(wf.jobs[name], ctx), true, name);
    }
    if (selected) {
      const rag = wf.jobs["publish-windows-rag"].steps.find(s => s.name?.startsWith("Publish Windows RAG"));
      assert.equal(value(rag.env.REQUIRE_COMPONENTS, ctx), false);
    }
    assert.equal(enabled(wf.jobs["publish-windows-branch"], ctx), !selected);
  }
  delete ctx.inputs.artifact_only;
  assert.equal(enabled(wf.jobs["test-windows-installer"], ctx), true);
  assert.ok(needs(wf.jobs["publish-windows-branch"]).includes("test-windows-installer"));
  assert.notEqual(...groups, "a CI-only dispatch must not cancel a normal publisher");
});

test("macOS DMG builds select an authorized self-hosted runner only when requested manually", () => {
  const wf = workflow("macos-installer");
  const input = wf.on.workflow_dispatch.inputs.use_local_runner;
  assert.equal(input.type, "boolean");
  assert.equal(input.default, false);
  assert.equal(wf.on.workflow_call.inputs.use_local_runner, undefined);
  const runsOn = wf.jobs["build-macos-installer"]["runs-on"];
  for (const repository of ["fork/LazyMind", "LazyAGI/LazyMind"]) {
    const ctx = context("macos", "workflow_dispatch");
    ctx.github.repository = repository;
    assert.deepEqual(value(runsOn, ctx), ["macos-15"]);
    ctx.inputs.use_local_runner = false;
    assert.deepEqual(value(runsOn, ctx), ["macos-15"]);
    ctx.inputs.use_local_runner = true;
    assert.deepEqual(value(runsOn, ctx), ["self-hosted", "macOS", "ARM64", "lazymind-mac-build"]);
    ctx.github.event_name = "push";
    assert.deepEqual(value(runsOn, ctx), ["macos-15"]);
  }
});

test("artifact-only macOS dispatch tests and mirrors the installer without publishing updates", () => {
  const wf = workflow("macos-installer");
  const mode = wf.on.workflow_dispatch.inputs.artifact_only;
  assert.equal(mode?.type, "boolean");
  assert.equal(mode.default, false);
  assert.equal(wf.on.workflow_call.inputs.artifact_only, undefined);
  const steps = wf.jobs["build-macos-installer"].steps;
  const updateConfig = steps.find(s => s.id === "update_config");
  const handoff = steps.find(s => s.id === "handoff");
  for (const track of ["branch", "tag"]) {
    const ctx = completedInstaller("macos", track, track === "tag" ? "v1.2.0" : "feat-a");
    ctx.github.event_name = "workflow_dispatch";
    ctx.steps.zip_notarization = { outputs: { status: track === "tag" ? "Accepted" : "skipped" } };
    for (const selected of [false, true]) {
      ctx.inputs.artifact_only = selected;
      const updateEnabled = track === "branch" && !selected;
      ctx.steps.update_config.outcome = enabled(updateConfig, ctx) ? "success" : "skipped";
      assert.equal(ctx.steps.update_config.outcome, updateEnabled ? "success" : "skipped");
      const verify = value(handoff.env.VERIFY, ctx);
      assert.equal(verify, updateEnabled);
      ctx.needs["build-macos-installer"].outputs.verify_publication = String(verify);
      assert.equal(enabled(steps.find(s => s.name === "Upload immutable update artifacts"), ctx), updateEnabled);
      assert.equal(enabled(steps.find(s => s.id === "install"), ctx), true);
      assert.equal(enabled(wf.jobs["mirror-macos-installer"], ctx), track === "branch");
      assert.equal(enabled(wf.jobs["publish-macos-rag"], ctx), track === "branch");
      // Even if the previous attempt had usable metadata, the dispatch flag
      // must close the update gate in this attempt.
      assert.equal(enabled(wf.jobs.native_evidence_ready, ctx), verify);
      assert.equal(enabled(wf.jobs.publish_macos_update, ctx), verify);
    }
  }
});

test("a manual artifact-only build of a release tag has a distinct installer mirror name on both platforms", () => {
  const windows = workflow("windows-installer").jobs["build-windows-installer"];
  const macos = workflow("macos-installer").jobs["build-macos-installer"];
  const exe = windows.steps.find(s => s.id === "package").run.match(/\$outputName = "([^"]+)"/)[1];
  const dmgStem = macos.steps.find(s => s.id === "package").run.match(/installer_stem="([^"]+)"/)[1];
  const version = "1.2.0";
  const sha = "d8496067";
  const steps = { version: { outputs: { artifact_version: version } } };
  for (const [artifactOnly, suffix] of [[false, ""], [true, "-artifact-only"]]) {
    const ctx = { inputs: { artifact_only: artifactOnly }, steps };
    assert.equal(value(exe, ctx).replace("$shortSha", sha),
      `LazyMind-windows-x64-installer-${version}-${sha}${suffix}.exe`);
    assert.equal(value(dmgStem, ctx).replace("${package_version}", version).replace("${short_sha}", sha),
      `LazyMind-macos-arm64-${version}-${sha}${suffix}`);
  }
});

test("macOS RAG signature failure leaves the installer and mirror available but blocks signed updates", () => {
  const jobs = workflow("macos-installer").jobs;
  const build = jobs["build-macos-installer"];
  const ctx = completedInstaller("macos", "branch", "feature");
  ctx.steps.native_rag = { outcome: "failure", conclusion: "success", outputs: {} };
  const attestation = build.steps.find(step => step.id === "native_rag");
  const handoff = build.steps.find(step => step.id === "handoff");
  assert.equal(attestation["continue-on-error"], true);
  assert.equal(value(handoff.env.VERIFY, ctx), false);
  ctx.needs.installer_ready.outputs.verified_component_catalog = value(handoff.env.CATALOG, ctx);
  assert.equal(ctx.needs.installer_ready.outputs.verified_component_catalog, "failed");
  assert.equal(enabled(build.steps.find(step => step.id === "install"), ctx), true);
  assert.equal(enabled(jobs["mirror-macos-installer"], ctx), true);
  assert.equal(enabled(jobs.native_evidence_ready, ctx), false);
  assert.equal(enabled(jobs.publish_macos_update, ctx), false);
});

test("macOS public metadata is consumed only from the same run and attempt", { skip: process.platform === "win32" }, t => {
  const jobs = workflow("macos-installer").jobs;
  const build = jobs["build-macos-installer"];
  const receiver = jobs.installer_ready;
  const ctx = completedInstaller("macos", "branch", "feat-a");
  const produce = build.steps.find(step => step.id === "handoff");
  const upload = build.steps.find(step => step.name === "Upload macOS installer handoff");
  const download = receiver.steps.find(step => step.uses?.startsWith("actions/download-artifact@"));
  const read = receiver.steps.find(step => step.id === "handoff");
  assert.equal(value(upload.with.name, ctx), "macos-installer-handoff-81-2");
  assert.equal(value(download.with.name, ctx), value(upload.with.name, ctx));
  assert.equal(download.with["digest-mismatch"], "error");
  for (const consumer of ["mirror-macos-installer", "publish-macos-rag"]) {
    assert.deepEqual(needs(jobs[consumer]), ["installer_ready", "build-macos-installer"]);
  }
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "lm-mac-handoff-"));
  t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  const handoff = path.join(cwd, download.with.path);
  fs.mkdirSync(handoff, { recursive: true });
  const env = { PATH: process.env.PATH, HOME: cwd, RUNNER_TEMP: handoff, GITHUB_OUTPUT: path.join(cwd, "output"),
    GITHUB_RUN_ID: ctx.github.run_id, GITHUB_RUN_ATTEMPT: ctx.github.run_attempt };
  const produced = spawnSync("bash", ["-euc", produce.run], { cwd, encoding: "utf8",
    env: { ...env, ...Object.fromEntries(Object.entries(produce.env).map(([key, expr]) => [key, String(value(expr, ctx))])) } });
  assert.equal(produced.status, 0, produced.stderr);
  const readMetadata = extra => spawnSync("bash", ["-euc", read.run], { cwd, encoding: "utf8", env: { ...env, ...extra } });
  const current = readMetadata({});
  assert.equal(current.status, 0, current.stderr);
  const line = fs.readFileSync(env.GITHUB_OUTPUT, "utf8").trim().split("\n").find(item => item.startsWith("record="));
  const record = JSON.parse(line.slice("record=".length));
  assert.equal(record.source_sha, ctx.github.sha);
  assert.equal(record.update_config_result, "success");
  for (const mismatched of [{ GITHUB_RUN_ID: "82" }, { GITHUB_RUN_ATTEMPT: "3" }]) {
    fs.writeFileSync(env.GITHUB_OUTPUT, "");
    assert.notEqual(readMetadata(mismatched).status, 0);
    assert.equal(fs.readFileSync(env.GITHUB_OUTPUT, "utf8"), "", "a prior handoff was exposed as trusted publisher input");
  }
});

function protectedTagPublication(platform, spec) {
  const tag = manualTagRelease(platform, true);
  const caller = workflow("desktop-release").jobs[`publish_${platform}_update`];
  tag.inputs = calledInputs(spec, caller, tag);
  return tag;
}

for (const platform of platforms) {
  for (const [track, ref] of [["branch", "feat-a"], ["branch", "feat-b"], ["tag", "v1.2.0"]]) {
    test(`${platform} publishes ${ref} from the ordinary installer into its configured ${track} policy`, () => {
      const installer = workflow(platform + "-installer");
      const release = workflow("desktop-release");
      const spec = workflow("desktop-update-publish");
      const dispatch = track === "tag" ? manualTagRelease(platform, true) : completedInstaller(platform, track, ref);
      const smoke = platform === "macos" ? "native_evidence_ready" : `test-${platform}-installer`;
      const owner = track === "tag" ? release : installer;
      const candidates = calls(owner).filter(([, j]) => enabled(j, dispatch) &&
        (track === "tag" ? needs(j).includes(platform) : true));
      assert.equal(candidates.length, 1, "exactly one publisher for the selected platform and run");
      const job = candidates[0][1];
      if (track === "branch") {
        assert.ok(needs(job).includes(smoke), "ordinary installed-package tests gate publication");
        for (const result of ["failure", "skipped"]) {
          const failed = { ...dispatch, needs: { ...dispatch.needs, [smoke]: { result } },
            success: () => false, failure: () => result === "failure" };
          // Without a status-check function, Actions implicitly requires all dependencies to succeed.
          const admits = /\b(?:always|cancelled|success|failure)\(/.test(job.if ?? "") && enabled(job, failed);
          assert.equal(admits, false, `installer ${result} must block publication`);
        }
      }
      else assert.equal(admittedOfficialCalls(installer, { ...dispatch, inputs: calledInputs(installer, release.jobs[platform], dispatch) }).length, 0,
        "nested tag workflow cannot publish twice");
      const inputs = calledInputs(spec, job, dispatch);
      assert.equal(inputs.platform, platform);

      assert.equal(inputs.update_track, track);

      const ctx = { ...dispatch, inputs };
      const stage = spec.jobs.publish;
      assert.ok(enabled(stage, ctx), "successful native evidence must reach publication");
      const tag = protectedTagPublication(platform, spec);
      const tagEnvironment = value(stage.environment, tag);
      const environment = value(stage.environment, ctx);
      assert.ok(environment && tagEnvironment);
      if (track === "branch") {
        assert.notEqual(environment, tagEnvironment, "branch publish must use a separate environment");
        const otherRef = ref === "feat-a" ? "feat-b" : "feat-a";
        const other = completedInstaller(platform, "branch", otherRef);
        const otherCalls = calls(owner).filter(([, j]) => enabled(j, other));
        assert.equal(otherCalls.length, 1);
        other.inputs = calledInputs(spec, otherCalls[0][1], other);
        assert.equal(other.inputs.update_track, inputs.update_track);
        assert.equal(value(stage.environment, other), environment, "all branches share one publication environment");
      }
      const policyURL = `https://modelscope.cn/datasets/fixture/updates/resolve/master/${track}/${platform}/policy.json`;
      const publicConfig = JSON.stringify({ policyURL });
      // Simulate the public configuration from the environment actually chosen by the job.
      ctx.vars = { ...ctx.vars, LAZYMIND_MAC_UPDATE_CONFIG_JSON: platform === "macos" ? publicConfig : "{}",
        LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: platform === "windows" ? publicConfig : "{}" };
      const upload = stage.steps.find(s => s.run?.includes("desktop/scripts/publish-desktop-update.py"));
      assert.ok(upload && enabled(upload, ctx));
      const env = { ...spec.env, ...stage.env, ...upload.env };
      assert.equal(value(env.LAZYMIND_EXPECTED_UPDATE_POLICY_URL, ctx), policyURL,
        "the publisher's destination must come from trusted environment configuration");
    });
  }
  test(`${platform} branch dispatch cannot select the tag publication environment with a tag input`, () => {
    const spec = workflow("desktop-update-publish");
    const tag = protectedTagPublication(platform, spec);
    const tagJob = spec.jobs.publish;
    const tagEnvironment = value(tagJob.environment, tag);
    const branch = completedInstaller(platform, "branch", "feat-a");
    branch.inputs = { ...tag.inputs, update_track: "tag" };
    assert.ok(enabled(tagJob, tag) && tagEnvironment, "protected tag can publish after native verification");
    const reachesTagEnvironment = enabled(tagJob, branch) && value(tagJob.environment, branch) === tagEnvironment;
    assert.equal(reachesTagEnvironment, false, "a caller input cannot authorize the tag publishing credentials");
  });
}

function platformRun(platform) {
  const spec = workflow("desktop-update-publish");
  const ctx = manualTagRelease(platform, true);
  ctx.inputs = calledInputs(spec, workflow("desktop-release").jobs[`publish_${platform}_update`], ctx);
  ctx.vars.LAZYMIND_UPDATE_MODELSCOPE_REPO = "fixture/updates";
  ctx.vars[platform === "macos" ? "LAZYMIND_MAC_UPDATE_CONFIG_JSON" : "LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON"] =
    JSON.stringify({ mode: platform === "macos" ? "official" : "windows-policy", policyURL: "https://modelscope.cn/datasets/fixture/updates/resolve/master/tag/policy.json" });
  ctx.vars[platform === "macos" ? "LAZYMIND_PUBLISH_MAC_CONFIG_JSON" : "LAZYMIND_PUBLISH_WINDOWS_CONFIG_JSON"] =
    ctx.vars[platform === "macos" ? "LAZYMIND_MAC_UPDATE_CONFIG_JSON" : "LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON"];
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
    local current="" history="" evidence="" metadata=false forward=false output="" policy="" expected="" tool=""
    until [[ "$1" == desktop/scripts/*.py ]]; do shift; done
    tool="$1"; shift
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --current|--directory) current="$2";; --history) history="$2";; --release-metadata) metadata=true; shift; continue;;
        --core-forward) forward=true; shift; continue;; --evidence) evidence="$2";;
        --output-dir) output="$2";; --policy) policy="$2";; --expected-policy-sha256) expected="$2";;
        --repo|--validator|--config|--platform) ;; *) return 90;;
      esac
      shift 2
    done
    if [[ "$tool" == */prepare-update-ci-plan.py ]]; then
      [[ "$metadata" == true && "$forward" == true && -n "$history" && -d "$current" &&
         -f "$history/$LANE/origin/release.json" && -f "$evidence/$LANE/origin.json" ]] || return 91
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
      const artifactRun = platform === "macos" ? "81-2" : "81";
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
          if (name === `desktop-update-${platform}-${artifactRun}`) write(dest, "target/release.json", "{}");
          else if (name === `desktop-format-evidence-${platform}-${artifactRun}`) {
            write(dest, `${platform}-policy-sha256`, (stale ? "b".repeat(64) : digest) + "\n");
            write(dest, `records/${platform}/origin/release.json`, "{}");
            write(dest, `evidence/${platform}/origin.json`, "{}");
          } else assert.fail("single-platform publication requested " + name);
        }
        if (!step.run || !["prepare-update-ci-plan.py", "update-publisher\" sign", "publish-desktop-update.py"].some(s => step.run.includes(s))) continue;
        const env = { PATH: process.env.PATH, HOME: dir, RUNNER_TEMP: dir, PUBLIC_SHA: digest };
        for (const [k, setting] of Object.entries(step.env || {})) env[k] = String(value(setting, ctx));
        const call = spawnSync("/bin/bash", ["-euc", publicationBoundary(dir, platform) + "\n" + step.run], { env, cwd: dir, encoding: "utf8" });
        if (call.status !== 0) { failedStep = step; break; }
      }
      assert.deepEqual(requests.sort(), [`desktop-update-${platform}-${artifactRun}`, `desktop-format-evidence-${platform}-${artifactRun}`].sort());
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

test("a standalone macOS installer dispatch cannot publish the official tag policy", () => {
  const spec = workflow("macos-installer");
  const ctx = manualTagRelease("macos", undefined);
  ctx.inputs.artifact_only = false;
  assert.equal(enabled(spec.jobs.publish_macos_update, ctx), false);
});

test("the build configuration alone cannot authorize the publication signing step", () => {
  const { job, ctx } = platformRun("windows");
  const step = job.steps.find(s => s.name === "Prepare plan from actual releases and signed history");
  ctx.vars.LAZYMIND_PUBLISH_WINDOWS_CONFIG_JSON = "";
  const env = { PATH: process.env.PATH };
  for (const [key, expression] of Object.entries(step.env)) env[key] = String(value(expression, ctx));
  const result = spawnSync("bash", ["-euc", step.run], { env, encoding: "utf8" });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Configure the public update identity/);
});

for (const platform of platforms) {
  test(`${platform} branch RAG mirror keeps main's optional token when update publication is paused`, () => {
    const installer = workflow(platform + "-installer");
    const step = installer.jobs[`publish-${platform}-rag`].steps.find(s => s.run?.includes("publish-python-components.py"));
    const ctx = completedInstaller(platform, "branch", "feat-a");
    ctx.matrix = { host: "ms" };
    ctx.vars.LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON = JSON.stringify({ mode: "windows-policy" });
    ctx.needs[`build-${platform}-installer`].outputs.update_enabled = "true";
    for (const [flag, expected] of [["false", 0], ["true", 1]]) {
      ctx.vars.LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED = flag;
      const env = { PATH: process.env.PATH, MIRROR_HOST: "ms", OFFICIAL_RELEASE: "false", IS_RELEASE: "false",
        REQUIRE_COMPONENTS: String(value(step.env.REQUIRE_COMPONENTS, ctx)), UPLOAD_TOKEN: "" };
      if (platform === "macos") {
        env.VERIFIED_COMPONENT_CATALOG = value(step.env.VERIFIED_COMPONENT_CATALOG, ctx);
        assert.equal(env.VERIFIED_COMPONENT_CATALOG, "c".repeat(64));
      }
      env.HOME = os.tmpdir();
      const result = spawnSync("bash", ["-euc", step.run], { env, encoding: "utf8" });
      assert.equal(result.status, expected, result.stderr);
      assert.match(result.stdout + result.stderr, expected ? /::error::/ : /::warning::/);
    }
  });
}

for (const platform of platforms) for (const name of [`mirror-${platform}-installer`, `publish-${platform}-rag`]) {
  const wf = workflow(platform + "-installer");
  const mac = platform === "macos";
  const job = wf.jobs[name];
  const upload = job.steps.find(s => s.env?.UPLOAD_TOKEN);
  const mirror = name.startsWith("mirror-");
  const alternate = { ref: "refs/heads/other", commit: "b".repeat(40) };

  function uploadContext({ host = "ms", ref = "", artifactOnly = false, tag = false, branchConfig = false, commit } = {}) {
    const ctx = tag ? manualTagRelease(platform, true) : completedInstaller(platform, "branch", "fix-1211");
    ctx.inputs = tag ? calledInputs(wf, workflow("desktop-release").jobs[platform], ctx)
      : { git_ref: ref, artifact_only: artifactOnly };
    ctx.matrix.host = host;
    ctx.vars[mac ? "LAZYMIND_MAC_UPDATE_CONFIG_JSON" : "LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON"] = "";
    ctx.vars[mac ? "LAZYMIND_MAC_UNSIGNED_UPDATE_TEST_CONFIG_JSON" : "LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON"] =
      mac ? '{"mode":"unsigned-test"}' : '{"mode":"windows-policy"}';
    ctx.vars[mac ? "LAZYMIND_MAC_BRANCH_UPDATE_CONFIG_JSON" : "LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON"] = branchConfig ? '{"mode":"windows-policy"}' : "";
    ctx.vars.LAZYMIND_MS_COMPONENT_REPO = "fixture/updates";
    if (commit) ctx.steps.checkout.outputs.commit = commit;
    const outputs = ctx.needs[mac ? "installer_ready" : "build-windows-installer"].outputs;
    if (mac) {
      outputs.source_sha = value(wf.jobs["build-macos-installer"].steps.find(s => s.id === "handoff").env.SOURCE_SHA, ctx);
      if (artifactOnly) outputs.update_config_result = "skipped";
    } else {
      outputs.source_sha = value(wf.jobs["build-windows-installer"].outputs.source_sha, ctx);
      outputs.update_enabled = String(value(wf.env.LAZYMIND_WINDOWS_UPDATE_ENABLED, ctx));
      outputs.artifact_name = "fixture.exe";
    }
    return ctx;
  }

  test(`${name} allows only HF jobs to fail on branch and tag`, () => {
    assert.equal(job.strategy["fail-fast"], false);
    for (const tag of [false, true]) {
      for (const host of ["ms", "hf"]) {
        const ctx = uploadContext({ host, tag });
        assert.ok(ready(job, ctx) && enabled(upload, ctx));
        assert.equal(value(job["continue-on-error"], ctx) ?? false, host === "hf");
        assert.ok(!value(upload["continue-on-error"], ctx));
      }
    }
  });

  test(`${name} scopes ModelScope credentials to the dispatched source and publication track`, () => {
    const { sha, ref, ref_name } = uploadContext().github;
    const checkout = job.steps.find(s => s.uses?.startsWith("actions/checkout@"));
    for (const gitRef of ["", sha, ref, ref_name]) {
      const ctx = uploadContext({ ref: gitRef });
      assert.equal(ready(job, ctx), true);
      assert.equal(value(job.environment, ctx), "desktop_updates_test");
      assert.equal(value(checkout.with.ref, ctx), sha);
      assert.equal(checkout.with["persist-credentials"], false);
    }
    const unconfigured = uploadContext();
    unconfigured.vars[mac ? "LAZYMIND_MAC_UNSIGNED_UPDATE_TEST_CONFIG_JSON" : "LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON"] = "";
    for (const ctx of [uploadContext({ branchConfig: true }), unconfigured, uploadContext({ artifactOnly: true })]) {
      assert.equal(value(job.environment, ctx), "desktop_updates_test");
    }
    const tag = uploadContext({ tag: true });
    assert.equal(ready(job, tag), true);
    assert.equal(value(job.environment, tag), "desktop_updates_test");
    tag.vars[mac ? "LAZYMIND_MAC_UPDATE_CONFIG_JSON" : "LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON"] = '{"trustDomain":"explicit"}';
    assert.equal(value(job.environment, tag), "desktop_updates");
    const unprotected = uploadContext({ tag: true });
    unprotected.github.ref_protected = false;
    assert.equal(ready(job, unprotected), false);
    assert.equal(value(checkout.with.ref, tag), sha);
    const otherTag = uploadContext({ tag: true });
    otherTag.needs[mac ? "installer_ready" : "build-windows-installer"].outputs.release_tag = "v9.9.9";
    for (const ctx of [otherTag, uploadContext({ tag: true, commit: alternate.commit })]) {
      assert.equal(ready(job, ctx), false, "a different build cannot publish under this tag");
    }
    for (const ctx of [uploadContext({ host: "hf" }), uploadContext({ tag: true, host: "hf" }), uploadContext(alternate),
      uploadContext({ ref: alternate.ref }), uploadContext({ commit: alternate.commit })]) {
      assert.equal(ready(job, ctx), true);
      assert.equal(value(job.environment, ctx), mac ? "mac_dev" : "");
      assert.equal(value(checkout.with.ref, ctx), mac ? sha : ctx.steps.checkout.outputs.commit);
    }
  });

  test(`${name} passes the selected credential to its publisher and preserves missing-token behavior`, () => {
    const api = { MODELSCOPE_API_TOKEN: "api-fixture", MODELSCOPE_UPDATE_TOKEN: "update-fixture", HF_TOKEN: "hf-fixture" };
    const update = { MODELSCOPE_UPDATE_TOKEN: api.MODELSCOPE_UPDATE_TOKEN };
    const fallback = { MODELSCOPE_API_TOKEN: api.MODELSCOPE_API_TOKEN };
    const missing = mirror ? "skip" : "error";
    for (const [options, secrets, expected] of [
      [{ branchConfig: true }, {}, missing], [alternate, {}, mac ? missing : "skip"], [alternate, api, "api-fixture"],
      [{ branchConfig: true }, api, "update-fixture"], [{ commit: alternate.commit }, api, "api-fixture"],
      [alternate, update, mac ? missing : mirror ? "skip" : "update-fixture"],
      [{ tag: true }, {}, missing], [{ tag: true }, api, "update-fixture"], [{ tag: true }, fallback, "api-fixture"],
      [{ tag: true }, update, "update-fixture"], [{ tag: true, host: "hf" }, api, "hf-fixture"],
      [{ host: "hf" }, api, "hf-fixture"], [{ host: "hf" }, update, "skip"], [{ host: "hf" }, fallback, "skip"],
      [{}, api, "update-fixture"], [{}, update, "update-fixture"], [{}, fallback, "api-fixture"],
      [{}, { HF_TOKEN: api.HF_TOKEN }, mac ? missing : "error"],
      [{ artifactOnly: true }, api, "update-fixture"], [{ artifactOnly: true }, update, "update-fixture"],
      [{ artifactOnly: true }, {}, mac ? "skip" : "error"],
    ]) {
      const ctx = uploadContext(options);
      const { host } = ctx.matrix;
      ctx.secrets = secrets;
      ctx.env = Object.fromEntries(Object.entries(wf.env).map(([k, v]) => [k, String(value(v, ctx) ?? "")]));
      for (const [k, v] of Object.entries(job.env ?? {})) ctx.env[k] = String(value(v, ctx) ?? "");
      const env = { ...ctx.env, PATH: process.env.PATH, HOME: os.tmpdir(), GITHUB_STEP_SUMMARY: os.devNull };
      for (const [k, v] of Object.entries(upload.env)) env[k] = String(value(v, ctx) ?? "");
      assert.equal(ready(job, ctx) && enabled(upload, ctx), true);
      if (options.artifactOnly) assert.equal(value(job.environment, ctx), "desktop_updates_test");
      const token = mirror ? "UPLOAD_TOKEN" : host === "ms" ? "MODELSCOPE_API_TOKEN" : "HF_TOKEN";
      const run = `uv() { echo "publisher $(printenv ${token}) $*"; }\n${upload.run}`;
      const result = spawnSync("bash", ["-euc", run], { env, encoding: "utf8" });
      const output = result.stdout + result.stderr;
      if (expected === "error" || expected === "skip") {
        assert.equal(value(job["continue-on-error"], ctx) ?? false, host === "hf");
        assert.ok(!value(upload["continue-on-error"], ctx));
        assert.equal(result.status, expected === "error" ? 1 : 0, output);
        assert.match(output, expected === "error" ? /::error::/ : /::warning::/);
        assert.doesNotMatch(output, /publisher /);
      } else {
        assert.equal(result.status, 0, output);
        assert.ok(output.includes(`publisher ${expected} `), output);
        assert.ok(output.includes(mirror ? "publish-installer-mirror.py" : "publish-python-components.py"), output);
        assert.ok(output.includes(`--host ${host} --repo ${host === "ms" ? "fixture/updates" : "LazyAGI/LazyMind"}`), output);
      }
    }
  });
}

function existingTemplate(platform, updateRepo, legacyWindows = false) {
  const mac = platform === "macos", keyId = mac ? "existing-mac" : "existing-win";
  const seed = { mode: mac ? "unsigned-test" : "windows-policy", trustDomain: "prior", audience: mac ? "test" : "official",
    channel: mac ? "personal-test" : "stable", signingIdentity: mac ? "adhoc" : "Windows QA", updaterProtocol: 2,
    policyURL: `https://modelscope.cn/datasets/${updateRepo}/resolve/master/updates/${mac ? "unsigned-test" : "windows-test"}/existing/policy.json`,
    allowedOrigins: ["https://modelscope.cn"], publicKeys: { [keyId]: Buffer.alloc(32, 1).toString("base64") } };
  if (!mac && legacyWindows) Object.assign(seed, { mode: "official", channel: "canary" });
  const name = mac ? "LAZYMIND_MAC_UNSIGNED_UPDATE_TEST_CONFIG_JSON" : "LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON";
  const id = mac ? "LAZYMIND_UPDATE_POLICY_KEY_ID" : "LAZYMIND_WINDOWS_TEST_UPDATE_POLICY_KEY_ID";
  return { name, id, seed, vars: { [name]: JSON.stringify(seed), LAZYMIND_UPDATE_MODELSCOPE_REPO: updateRepo, [id]: keyId } };
}

test("legacy branch environment uses the existing signer, dataset and caller token without new variables", t => {
  const spec = workflow("desktop-update-publish");
  const updateRepo = "fixture/updates";
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "lm-existing-branch-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  for (const [platform, actor, triggeringActor] of [
    ["macos", "fixture", "fixture"],
    ["windows", "fixture", "fixture"],
    ["windows", "collaborator", "collaborator"],
    ["windows", "collaborator", "other-collaborator"],
  ]) {
    const ctx = completedInstaller(platform, "branch", "feature/desktop");
    Object.assign(ctx.github, { actor, triggering_actor: triggeringActor });
    const mac = platform === "macos";
    const { name, seed, vars } = existingTemplate(platform, updateRepo, true);
    ctx.vars = vars;
    ctx.secrets = { MODELSCOPE_API_TOKEN: "caller-token-fixture" };
    const installer = workflow(platform + "-installer");
    const caller = installer.jobs[mac ? "publish_macos_update" : "publish-windows-branch"];
    assert.ok(enabled(caller, ctx));
    assert.equal(value(caller.secrets.MODELSCOPE_UPDATE_TOKEN, ctx), "caller-token-fixture");
    ctx.inputs = calledInputs(spec, caller, ctx);
    assert.ok(enabled(spec.jobs.publish, ctx));
    assert.equal(value(spec.jobs.publish.environment, ctx), "desktop_updates_test");
    const step = spec.jobs.publish.steps.find(s => s.id === "existing_branch");
    assert.equal(enabled(step, ctx), true);
    const env = { PATH: process.env.PATH, GITHUB_OUTPUT: path.join(dir, platform + "-" + triggeringActor) };
    for (const [k, setting] of Object.entries(step.env)) env[k] = String(value(setting, ctx));
    const run = spawnSync("bash", ["-euc", step.run], { cwd: root, env, encoding: "utf8" });
    assert.equal(run.status, 0, run.stderr);
    const published = JSON.parse(fs.readFileSync(env.GITHUB_OUTPUT, "utf8").trim().slice("config=".length));
    assert.equal(published.policyURL, new URL("in-place/branch/policy.json", seed.policyURL).href);
    assert.deepEqual(published.publicKeys, seed.publicKeys);
    if (!mac) {
      const key = "WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY";
      assert.equal(caller.secrets[key], "${{ secrets.WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY }}",
        "the caller must pass the environment secret by name to the reusable publisher");
      const signing = spec.jobs.publish.steps.find(s => s.name === "Assemble and sign explicit update policy");
      ctx.secrets[key] = "environment-key-fixture";
      assert.equal(value(signing.env.UPDATE_PRIVATE_KEY, ctx), ctx.secrets[key]);
      const unconfigured = { ...ctx, vars: { ...ctx.vars, [name]: "" } };
      assert.notEqual(value(spec.jobs.publish.environment, unconfigured), "desktop_updates_test");
      assert.equal(enabled(step, unconfigured), false);
      assert.equal(value(signing.env.UPDATE_PRIVATE_KEY, unconfigured), "");
    }
    ctx.inputs.update_track = "tag";
    assert.equal(enabled(step, ctx), false);
  }
});

for (const platform of platforms) {
  test(platform + " protected tag reuses the installer template and signs only the matching policy", { skip: process.platform === "win32" }, t => {
    const mac = platform === "macos", dir = fs.mkdtempSync(path.join(os.tmpdir(), "lm-tag-"));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    fs.symlinkSync(path.join(root, "desktop"), path.join(dir, "desktop"));
    const { id, seed, vars } = existingTemplate(platform, "fixture/updates");
    const ctx = manualTagRelease(platform, true);
    ctx.github.repository = "LazyAGI/LazyMind";
    ctx.hashFiles = () => "fixture-hash";
    ctx.vars = { ...vars, LAZYMIND_MAC_UNSIGNED_UPDATE_TEST_MINIMUM_SYSTEM_VERSION: "13.0.0", LAZYMIND_WINDOWS_UPDATE_MINIMUM_SYSTEM_VERSION: "10.0.22631" };
    const release = workflow("desktop-release"), installer = workflow(platform + "-installer");
    const buildName = "build-" + platform + "-installer", build = installer.jobs[buildName];
    const config = build.steps.find(s => s.id === (mac ? "update_config" : "publication_config"));
    const buildCtx = { ...ctx, inputs: calledInputs(installer, release.jobs[platform], ctx),
      secrets: mac ? { APPLE_TEAM_ID: "ABCDEFGHIJ" } : {}, env: {} };
    const resolve = (fields, scope) => Object.fromEntries(Object.entries(fields).map(([k, v]) => [k, String(value(v, scope) ?? "")]));
    buildCtx.env = resolve(installer.env, buildCtx);
    assert.ok(enabled(config, buildCtx));
    const env = { PATH: process.env.PATH, NODE_OPTIONS: "--preserve-symlinks-main", GITHUB_OUTPUT: path.join(dir, "output"),
      GITHUB_ENV: path.join(dir, "env"), LAZYMIND_UPDATE_MINIMUM_SYSTEM_VERSION: buildCtx.env.LAZYMIND_UPDATE_MINIMUM_SYSTEM_VERSION };
    const read = file => Object.fromEntries(fs.readFileSync(file, "utf8").trim().split("\n").map(line => line.split(/=(.*)/s)));
    const run = (step, scope, script = step.run) => spawnSync("bash", ["-euc", script], {
      cwd: dir, encoding: "utf8", env: { ...env, ...resolve(step.env, scope) } });
    // Exercise the same selector with the PowerShell step's real inputs on non-Windows runners.
    assert.match(config.run, /node desktop\/scripts\/select-installer-update-config\.mjs/);
    const built = run(config, buildCtx, mac ? config.run : "node desktop/scripts/select-installer-update-config.mjs");
    assert.equal(built.status, 0, built.stderr);
    const embedded = JSON.parse(mac ? read(env.GITHUB_ENV).LAZYMIND_UPDATE_BUILD_CONFIG_JSON : built.stdout);
    assert.equal(embedded.policyURL, new URL(mac ? "in-place/tag/unified/policy.json" : "in-place/tag/policy.json", seed.policyURL).href);
    assert.equal(embedded.channel, "tag");
    assert.deepEqual(embedded.publicKeys, seed.publicKeys);
    if (mac) {
      assert.equal(build.environment, "mac_dev");
      assert.equal(embedded.mode, "official");
      assert.equal(embedded.signingIdentity, buildCtx.secrets.APPLE_TEAM_ID);
      assert.equal(read(env.GITHUB_ENV).LAZYMIND_UPDATE_MINIMUM_SYSTEM_VERSION, "13.0.0");
      ctx.steps.update_config.outputs = read(env.GITHUB_OUTPUT);
      const outputs = { tag_config_sha256: value(build.outputs.tag_config_sha256, ctx) };
      ctx.needs.macos.outputs.tag_config_sha256 = value(installer.on.workflow_call.outputs.tag_config_sha256.value, { jobs: { [buildName]: { outputs } } });
      assert.equal(ctx.needs.macos.outputs.tag_config_sha256, createHash("sha256").update(JSON.stringify(embedded)).digest("hex"));
      assert.notEqual(run(config, { ...buildCtx, secrets: {} }).status, 0);
      assert.notEqual(run(config, { ...buildCtx, github: { ...ctx.github, ref_protected: false } }).status, 0);
    }
    const caller = release.jobs["publish_" + platform + "_update"], spec = workflow("desktop-update-publish");
    assert.ok(ready(caller, ctx));
    const key = mac ? "LAZYMIND_UPDATE_POLICY_PRIVATE_KEY" : "WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY";
    ctx.secrets = { [key]: "shared-" + platform, MODELSCOPE_UPDATE_TOKEN: "update-token", WINDOWS_POLICY_UPDATE_PRIVATE_KEY: "dedicated" };
    assert.equal(value(caller.secrets[key], ctx), ctx.secrets[key]);
    assert.equal(value(caller.secrets.MODELSCOPE_UPDATE_TOKEN, ctx), "update-token");
    assert.doesNotMatch(JSON.stringify([caller, spec]), /APPLE_|MAC_CSC_/);
    ctx.inputs = calledInputs(spec, caller, ctx);
    const job = spec.jobs.publish;
    assert.ok(enabled(job, ctx));
    assert.equal(value(job.environment, ctx), "desktop_updates_test");
    const identity = job.steps.find(s => s.run?.includes("select-installer-update-config.mjs") && enabled(s, ctx));
    const sign = job.steps.find(s => s.run?.includes('update-publisher" sign'));
    assert.ok(identity && job.steps.indexOf(identity) < job.steps.indexOf(sign) && !identity["continue-on-error"]);
    const download = job.steps.find(s => s.with?.path && value(s.with.path, ctx) === "publication/current-" + platform);
    if (mac) assert.ok(download && job.steps.indexOf(download) < job.steps.indexOf(identity));
    const encoded = prepareUpdateBuildConfig({ configuration: embedded, packageVersion: "1.2.0",
      platform: mac ? "darwin" : "windows", arch: mac ? "arm64" : "amd64", signingMode: mac ? "developer-id" : "none" });
    const artifact = JSON.parse(Buffer.from(encoded, "base64").toString());
    const current = path.join(dir, "publication/current-" + platform, artifact.releaseId);
    fs.mkdirSync(current, { recursive: true });
    const publish = config => {
      fs.writeFileSync(path.join(current, "release.json"), JSON.stringify({ config }));
      fs.writeFileSync(env.GITHUB_OUTPUT, "");
      return run(identity, ctx);
    };
    const published = publish(artifact);
    assert.equal(published.status, 0, published.stderr);
    ctx.steps[identity.id] = { outputs: read(env.GITHUB_OUTPUT) };
    const expected = ctx.steps[identity.id].outputs.config;
    assert.deepEqual(JSON.parse(expected), embedded);
    for (const change of [{ trustDomain: "other" }, { policyURL: new URL("in-place/branch/policy.json", seed.policyURL).href },
      { publicKeys: { [vars[id]]: Buffer.alloc(32, 2).toString("base64") } }]) {
      const altered = publish({ ...artifact, ...change });
      if (altered.status === 0) assert.equal(read(env.GITHUB_OUTPUT).config, expected, "artifact must not redefine publishing trust");
    }
    for (const tool of ["prepare-update-ci-plan.py", "publish-desktop-update.py"]) {
      const step = job.steps.find(s => s.run?.includes(tool));
      assert.equal(value(step.env.EXISTING_BRANCH_PUBLIC_CONFIG, ctx), expected);
    }
    assert.ok(enabled(sign, ctx));
    assert.equal(value(sign.env.UPDATE_PRIVATE_KEY, ctx), ctx.secrets[key]);
    assert.equal(value(sign.env.UPDATE_KEY_ID, ctx), vars[id]);
    delete ctx.secrets[key];
    assert.equal(value(sign.env.UPDATE_PRIVATE_KEY, ctx) || "", "");
    if (mac) {
      assert.notEqual(publish({ ...artifact, signingIdentity: "JIHGFEDCBA" }).status, 0);
      assert.notEqual(publish({ ...artifact, signingIdentity: "adhoc" }).status, 0);
      const inputs = ctx.inputs;
      ctx.inputs = { ...inputs, tag_config_sha256: "" };
      assert.notEqual(publish(artifact).status, 0);
      ctx.inputs = inputs;
    }
    ctx.vars[id] = "unknown";
    assert.notEqual(publish(artifact).status, 0);
    ctx.github.ref_protected = false;
    assert.equal(enabled(job, ctx), false);
  });
}
