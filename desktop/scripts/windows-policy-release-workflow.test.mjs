import assert from "node:assert/strict";
import fs from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";

const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const workflow = name => yaml.load(fs.readFileSync(new URL(`../../.github/workflows/${name}.yml`, import.meta.url), "utf8"));
const releaseWorkflow = workflow("desktop-release");
const windowsWorkflow = workflow("windows-installer");
const publication = workflow("desktop-update-publish");
const privateKeyName = "WINDOWS_POLICY_UPDATE_PRIVATE_KEY";
const branchTestKeyName = "WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY";
const releaseKeyFixture = "official-windows-key-never-pass-outside-lane";
const branchTestKeyFixture = "v3-windows-key-never-pass-outside-lane";
const releasePublisher = "./.github/workflows/desktop-update-publish.yml";
const policyConfiguration = JSON.stringify({ mode: "windows-policy" });
const normalBuild = "build-windows-installer";
const privateKeySteps = workflow => Object.entries(workflow.jobs).flatMap(([job, definition]) =>
  (definition.steps ?? []).filter(step => [privateKeyName, branchTestKeyName].some(key => JSON.stringify(step.env ?? {}).includes(key)))
    .map(step => ({ job, step })));

function evaluate(expression, context) {
  if (typeof expression !== "string") return expression;
  const source = expression.match(/^\s*\$\{\{\s*([\s\S]*?)\s*\}\}\s*$/)?.[1];
  assert.ok(source, `expected a workflow expression but got ${expression}`);
  const javascript = source.replace(/\bneeds\.(\w+(?:-\w+)+)\b/g, (_, name) => `needs[${JSON.stringify(name)}]`);
  return vm.runInNewContext(javascript, {
    fromJSON: JSON.parse, startsWith: (value, prefix) => value.startsWith(prefix),
    ...context,
  }, { timeout: 300 });
}

function envValue(value, context) {
  return typeof value === "string" && value.trim().startsWith("${{") ? evaluate(value, context) : value;
}

function enabled(step, context) {
  if (step.if === undefined) return true;
  const expression = step.if.trim().startsWith("${{") ? step.if : "${{ " + step.if + " }}";
  return Boolean(evaluate(expression, context));
}

function signerContext(runnerOS) {
  return {
    github: { event_name: "push", ref: "refs/tags/v1.2.3", ref_name: "v1.2.3", ref_type: "tag", ref_protected: true, repository: "LazyAGI/LazyMind" },
    steps: { release: { outputs: { is_tag: "true" } } },
    inputs: { update_track: "tag", enable_updates: true, unsigned_update_test: false, platform: "windows" },
    runner: { os: runnerOS, arch: "X64" },
    matrix: { platform: "windows" },
    vars: {
      LAZYMIND_DESKTOP_UPDATES_ENABLED: "true", LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED: "true",
      LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: policyConfiguration,
      LAZYMIND_WINDOWS_POLICY_UPDATE_KEY_ID: "fixture-production-key-id",
    },
    env: { LAZYMIND_UPDATE_BUILD_CONFIG_JSON: policyConfiguration, LAZYMIND_WINDOWS_UPDATE_ENABLED: "true" },
    secrets: {
      [privateKeyName]: releaseKeyFixture, LAZYMIND_UPDATE_POLICY_PRIVATE_KEY: "legacy-official-key",
    },
    needs: { verify: { result: "success" } },
    cancelled: () => false, failure: () => false, success: () => true, always: () => true,
  };
}

function branchSignerContext(overrides = {}) {
  const context = signerContext("Windows");
  Object.assign(context.github, { event_name: "workflow_dispatch", ref: "refs/heads/feat-v05-1019", ref_name: "feat-v05-1019",
    ref_type: "branch", ref_protected: false, repository: "sunjh2222/LazyMind", sha: "a".repeat(40), ...overrides });
  context.inputs.update_track = "";
  context.inputs.enable_updates = false;
  context.inputs.git_ref = "";
  context.secrets[branchTestKeyName] = branchTestKeyFixture;
  context.vars.LAZYMIND_WINDOWS_TEST_UPDATE_POLICY_KEY_ID = "windows-qa-1";
  context.vars.LAZYMIND_WINDOWS_UPDATE_MINIMUM_SYSTEM_VERSION = "10.0.22631";
  return context;
}

test("Windows trial uses sealed build metadata and keeps latest installer smoke", () => {
  const trial = branchSignerContext();
  trial.inputs.update_track = "branch";
  trial.vars.LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON = policyConfiguration;
  trial.needs["build-windows-installer"] = { outputs: { windows_trial_evidence_ready: "true" } };
  const caller = windowsWorkflow.jobs["publish-windows-branch"];
  assert.ok(caller.needs.includes("test-windows-installer"));
  assert.ok(windowsWorkflow.jobs["test-windows-installer"].steps.some(step => step.name === "Run packaged application smoke"));
  assert.ok(windowsWorkflow.jobs["test-windows-installer"].steps.some(step => step.name === "Uninstall"));
  const evidenceReady = caller.with.windows_trial_artifact_evidence_ready;
  for (const [label, outputs, ordinaryConfig, skipNative] of [
    ["trial artifacts ready", { windows_trial_evidence_ready: "true" }, "", true],
    ["trial artifacts absent", {}, "", false],
    ["trial artifacts explicitly unready", { windows_trial_evidence_ready: "false" }, "", false],
    ["ordinary Windows branch configured", { windows_trial_evidence_ready: "true" }, policyConfiguration, false],
  ]) {
    trial.needs["build-windows-installer"].outputs = outputs;
    trial.vars.LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON = ordinaryConfig;
    const resolved = evaluate(evidenceReady, trial);
    assert.equal(Boolean(resolved), skipNative, label);
    trial.inputs.windows_trial_artifact_evidence_ready = Boolean(resolved);
    trial.needs.verify.result = "skipped";
    assert.equal(enabled(publication.jobs.verify, trial), !skipNative, label);
    assert.equal(enabled(publication.jobs.publish, trial), skipNative, label);
  }

  const official = signerContext("Windows");
  official.inputs.windows_trial_artifact_evidence_ready = true;
  official.needs.verify.result = "skipped";
  assert.equal(enabled(publication.jobs.verify, official), true);
  assert.equal(enabled(publication.jobs.publish, official), false);
});

test("the Windows trial fails before starting historical verification when metadata is missing", () => {
  const trial = branchSignerContext();
  trial.inputs.update_track = "branch";
  trial.vars.LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON = policyConfiguration;
  trial.needs["build-windows-installer"] = { outputs: { windows_trial_metadata_required: "true" } };
  const caller = windowsWorkflow.jobs["publish-windows-branch"];
  trial.inputs.windows_trial_metadata_required = evaluate(caller.with.windows_trial_metadata_required, trial);
  trial.inputs.windows_trial_artifact_evidence_ready = evaluate(caller.with.windows_trial_artifact_evidence_ready, trial);
  assert.equal(trial.inputs.windows_trial_metadata_required, true);
  assert.equal(trial.inputs.windows_trial_artifact_evidence_ready, false);
  const [guard] = publication.jobs.verify.steps;
  assert.equal(guard.name, "Require sealed build metadata for the Windows trial");
  assert.equal(enabled(guard, trial), true);
  assert.match(guard.run, /exit 1/);

  trial.vars.LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON = policyConfiguration;
  trial.inputs.windows_trial_metadata_required = evaluate(caller.with.windows_trial_metadata_required, trial);
  assert.equal(trial.inputs.windows_trial_metadata_required, false);
  assert.equal(enabled(guard, trial), false);
  assert.equal(enabled(guard, signerContext("Windows")), false);
});

function assertProtectedSigner(job, step, runnerOS) {
  const positive = signerContext(runnerOS);
  const receivesKey = context => {
    if (!enabled(job, context) || !enabled(step, context)) return false;
    const runner = job["runs-on"];
    if (typeof runner === "string" && runner.startsWith("windows-") && context.runner.os !== "Windows") return false;
    return Object.values(step.env ?? {}).some(value => envValue(value, context) === releaseKeyFixture);
  };
  assert.equal(receivesKey(positive), true, "protected Windows release tag must reach its dedicated signer");
  // Offer the sentinel key in each rejected context: the signer must reject the
  // workflow input itself, without relying on a missing Actions secret.
  for (const [label, context] of [
    ["unprotected tag", { ...positive, github: { ...positive.github, ref_protected: false } }],
    ["dispatch from the protected tag", { ...positive, github: { ...positive.github, event_name: "workflow_dispatch" } }],
    ["legacy Windows configuration", { ...positive,
      vars: { ...positive.vars, LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: JSON.stringify({ mode: "official" }) },
      env: { ...positive.env, LAZYMIND_UPDATE_BUILD_CONFIG_JSON: JSON.stringify({ mode: "official" }) } }],
    ["macOS", { ...positive, inputs: { ...positive.inputs, platform: "macos" }, runner: { ...positive.runner, os: "macOS" }, matrix: { platform: "macos" } }],
  ]) {
    assert.equal(receivesKey(context), false, label);
  }
}

function commands(script = "") {
  return script.replace(/`[ \t]*\r?\n[ \t]*/g, " ").split(/\r?\n/).map(line => line.trim());
}

function argumentVariable(command, option) {
  return command?.match(new RegExp(`${option}["']?(?:\\s+|,\\s*)"?(\\$(?:env:)?[A-Za-z][\\w]*)`, "i"))?.[1];
}

const isNodeManifestCommand = line => /^(?:&\s+)?node(?:\.exe)?\s/i.test(line) && /windows-policy-release\.mjs/.test(line);
const isNsisBuilderCommand = line =>
  /^(?:&\s+)?(?:pnpm(?:\.cmd)?|Invoke-Native\s+['"]pnpm(?:\.cmd)?['"])\s/i.test(line) &&
  /\belectron-builder\b/.test(line) && /(?:--win|-w)["']?(?:[\s,]+|=)['"]?nsis(?:[\s'",]|$)/i.test(line);

function packDirectoryArgument(step, packing) {
  const call = commands(step.run).find(line => isNsisBuilderCommand(line) && argumentVariable(line, "--prepackaged"));
  if (call) return argumentVariable(call, "--prepackaged");
  const delegate = commands(step.run).find(line => /^(?:&\s+|(?:pwsh|powershell)(?:\.exe)?\s)/i.test(line) &&
    /build-windows-x64\.ps1/.test(line) && argumentVariable(line, "-Prepackaged"));
  const actual = commands(packing).find(line => isNsisBuilderCommand(line) &&
    /^\$prepackaged$/i.test(argumentVariable(line, "--prepackaged") ?? ""));
  return actual ? argumentVariable(delegate, "-Prepackaged") : undefined;
}

test("the protected Windows tag still requests the configured Windows policy and only its own publication", () => {
  const vars = {
    LAZYMIND_DESKTOP_UPDATES_ENABLED: "true",
    LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED: "true",
    LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: JSON.stringify({ mode: "windows-policy" }),
  };
  const github = { event_name: "push", ref: "refs/tags/v1.2.3", ref_name: "v1.2.3", ref_type: "tag", ref_protected: true };
  const build = releaseWorkflow.jobs.windows;
  assert.equal(build.uses, "./.github/workflows/windows-installer.yml");
  assert.equal(evaluate(build.with.git_ref, { vars, github }), github.ref);
  const updates = evaluate(build.with.enable_updates, { vars, github });
  assert.equal(updates, true);
  assert.equal(evaluate(windowsWorkflow.env.LAZYMIND_UPDATE_BUILD_CONFIG_JSON, {
    inputs: { enable_updates: updates }, vars, github,
  }), vars.LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON);

  const publish = releaseWorkflow.jobs.publish_windows_update;
  assert.equal(publish.uses, releasePublisher);
  assert.deepEqual([publish.needs].flat(), ["windows"]);
  assert.equal(publish.with.platform, "windows");
  assert.equal(publish.with.source_build_run_id, undefined, "Windows upgrade verification uses signed public history");
  assert.equal(releaseWorkflow.jobs.publish_macos_update.with.platform, "macos");
});

test("the final staged Windows tree is signed between app packaging and NSIS packaging", () => {
  const steps = windowsWorkflow.jobs[normalBuild].steps;
  const signers = privateKeySteps(windowsWorkflow);
  assert.equal(new Set(signers.map(signer => signer.step)).size, 1, "the Windows Ed25519 keys go only to the shared manifest signer");
  assert.deepEqual(signers.map(signer => signer.job).sort(), [normalBuild]);
  const sign = signers.find(signer => signer.job === normalBuild).step;
  assertProtectedSigner(windowsWorkflow.jobs[normalBuild], sign, "Windows");
  assert.match(sign.run, /windows-policy-release\.mjs/);
  assert.doesNotMatch(JSON.stringify(sign.env), /\bWIN_CSC_LINK\b|MAC_CSC_LINK/);
  const signIndex = steps.indexOf(sign);
  const stageIndex = steps.findIndex((step, index) => index > signIndex && step.run?.includes("prepare-update-release.mjs"));
  assert.ok(signIndex > 0 && stageIndex > signIndex, "the signed tree precedes immutable release staging");
  const packing = fs.readFileSync(new URL("./build-windows-x64.ps1", import.meta.url), "utf8");
  const sealedCommand = commands(packing).find(line => isNsisBuilderCommand(line) && argumentVariable(line, "--prepackaged"));
  assert.ok(sealedCommand?.includes("'-c.nsis.packElevateHelper=false'"), "NSIS must not add an unsigned helper to the sealed directory");
  const appRoot = argumentVariable(commands(sign.run).find(isNodeManifestCommand), "--app-root");
  assert.match(appRoot ?? "", /^\$env:\w+$/i, "the actual manifest command receives the staged application path");
  const packs = steps.slice(signIndex + 1, stageIndex)
    .flatMap(step => {
      const arg = packDirectoryArgument(step, packing);
      return arg ? [{ step, arg }] : [];
    });
  assert.equal(packs.length, 1, "exactly one NSIS command consumes a prepackaged directory after the manifest step");
  const [{ step: pack, arg }] = packs;
  assert.match(arg, /^\$env:\w+$/i);
  const sourceBinding = sign.env?.[appRoot.split(":")[1]];
  const source = sourceBinding?.match(/^\s*\$\{\{\s*steps\.(?<id>[\w-]+)\.outputs\.(?<name>[\w-]+)\s*\}\}\s*$/);
  assert.ok(source, "the signer receives the actual prepackaging step's output directory");
  const producer = steps.slice(0, signIndex).find(step => step.id === source.groups.id);
  assert.ok(producer && /build-windows-x64\.ps1/.test(producer.run ?? ""), "the directory output comes from the Windows app packager");
  const output = source.groups.name;
  const outputAssignment = new RegExp(`${output}=.*(?:\\$env:GITHUB_OUTPUT|\\$GITHUB_OUTPUT)`, "i");
  assert.ok(commands(producer.run).some(line => outputAssignment.test(line)) || commands(packing).some(line => outputAssignment.test(line)),
    "the app packager emits the directory as an Actions output");

  const sealed = String.raw`C:\release with spaces\win-unpacked`;
  const context = { ...signerContext("Windows"), steps: { release: { outputs: { is_tag: "true" } }, [source.groups.id]: { outputs: { [output]: sealed } } } };
  assert.equal(envValue(sourceBinding, context), sealed);
  assert.equal(envValue(pack.env?.[arg.split(":")[1]], context), sealed,
    "the final NSIS --prepackaged operand resolves to the exact directory passed to --app-root");
  assert.equal(enabled(pack, context), true, "the protected Windows tag may reach final NSIS packaging");
});

test("formal Windows policy signing uses its own key and precedes policy publication", () => {
  const signers = privateKeySteps(publication);
  assert.equal(signers.length, 1, "the dedicated key may not reach native verification or artifact upload steps");
  assert.equal(signers[0].job, "publish");
  const signing = signers[0].step;
  assertProtectedSigner(publication.jobs[signers[0].job], signing, "Linux");
  const legacy = signerContext("Linux");
  legacy.vars.LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON = JSON.stringify({ mode: "official" });
  assert.equal(envValue(signing.env.UPDATE_PRIVATE_KEY, legacy), "", "legacy Windows publication must never receive the shared macOS key");
  const steps = publication.jobs.publish.steps;
  assert.match(signing.run, /update-publisher["']?\s+sign/);
  const upload = steps.find(step => step.run?.includes("publish-desktop-update.py"));
  assert.ok(upload && steps.indexOf(signing) < steps.indexOf(upload));
  assert.doesNotMatch(JSON.stringify(upload.env), new RegExp(privateKeyName));
  assert.ok(windowsWorkflow.jobs["publish-windows-rag"].steps.some(step => step.run?.includes("publish-python-components.py")),
    "the existing Windows RAG archive and catalog publication remains attached to the installer");
});

test("a Windows policy release requires native format evidence before policy publication", () => {
  const configuration = JSON.stringify({ mode: "windows-policy" });
  const context = {
    github: { event_name: "push", ref_type: "tag", ref_protected: true },
    inputs: { update_track: "tag", platform: "windows", unsigned_update_test: false },
    matrix: { platform: "windows" },
    vars: { LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: configuration },
  };
  const verify = publication.jobs.verify;
  assert.equal(enabled(verify, context), true);
  assert.match(evaluate(verify["runs-on"], context), /^windows-/);
  const release = verify.steps.find(step => step.uses?.startsWith("actions/download-artifact") && step.with?.path === "publication/current");
  const format = verify.steps.find(step => step.run?.includes("verify-update-ci-pairs.py"));
  assert.ok(release && format && verify.steps.indexOf(release) < verify.steps.indexOf(format));
  assert.equal(enabled(release, context), true);
  assert.equal(enabled(format, context), true);
  assert.notEqual(format["continue-on-error"], true);
  assert.doesNotMatch(format.run, /verify-update-ci-pairs\.py[^\n]*\|\|\s*true/);
  const publish = publication.jobs.publish;
  assert.deepEqual([publish.needs].flat(), ["verify"]);
  for (const result of ["success", "failure", "skipped"]) {
    assert.equal(enabled(publish, { ...context, needs: { verify: { result } }, cancelled: () => false, failure: () => result === "failure" }),
      result === "success");
  }
});

test("configured branch builds select only the branch key", () => {
  const ctx = branchSignerContext({ repository: "fixture/LazyMind", ref: "refs/heads/feat-b", ref_name: "feat-b" });
  ctx.vars.LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON = policyConfiguration;
  ctx.steps.release.outputs.is_tag = "false";
  const normal = windowsWorkflow.jobs[normalBuild];
  assert.equal(enabled(normal, ctx), true);
  const sign = normal.steps.find(s => s.name === "Sign the final Windows installed manifest");
  ctx.secrets.WINDOWS_BRANCH_UPDATE_POLICY_PRIVATE_KEY = "branch fixture";
  assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_PRIVATE_KEY, ctx), "branch fixture");
});

test("existing Windows test signer seals the dispatched commit in each configured repository", () => {
  const job = windowsWorkflow.jobs[normalBuild];
  const checkout = job.steps.find(s => s.name === "Checkout");
  const sign = job.steps.find(s => s.name === "Sign the final Windows installed manifest");
  const base = branchSignerContext({ ref: "refs/heads/feature/desktop", ref_name: "feature/desktop",
    actor: "collaborator", triggering_actor: "other-collaborator" });
  base.vars.LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON = JSON.stringify({ mode: "official" });
  base.steps.release.outputs.is_tag = "false";
  for (const [ref, repository, allowed] of [
    ["", "sunjh2222/LazyMind", true], ["", "LazyAGI/LazyMind", true],
    [base.github.sha, "LazyAGI/LazyMind", true], [base.github.ref_name, "LazyAGI/LazyMind", true],
    [base.github.ref, "LazyAGI/LazyMind", true], ["refs/heads/unrelated", "LazyAGI/LazyMind", false],
  ]) {
    const ctx = { ...base, inputs: { ...base.inputs, git_ref: ref }, github: { ...base.github, repository } };
    ctx.env.LAZYMIND_WINDOWS_EXISTING_BRANCH_SIGNER = String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_EXISTING_BRANCH_SIGNER, ctx));
    assert.equal(evaluate(job.environment, ctx) === "desktop_updates_test", allowed);
    assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_PRIVATE_KEY, ctx) === branchTestKeyFixture, allowed);
    if (allowed) {
      ctx.steps.pinned_source = { outputs: {} };
      ctx.env.INSTALLER_SOURCE_OVERRIDE = envValue(windowsWorkflow.env.INSTALLER_SOURCE_OVERRIDE.trim(), ctx);
      assert.equal(envValue(checkout.with.ref, ctx), ctx.github.sha);
    }
  }
});
