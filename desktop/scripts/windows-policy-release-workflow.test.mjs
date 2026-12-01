import assert from "node:assert/strict";
import fs from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";
import { prepareUpdateBuildConfig } from "./prepare-update-build-config.mjs";
import { normalizeReleaseTag } from "./resolve-release-version.mjs";

const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");
const workflow = name => yaml.load(fs.readFileSync(new URL(`../../.github/workflows/${name}.yml`, import.meta.url), "utf8"));
const releaseWorkflow = workflow("desktop-release");
const windowsWorkflow = workflow("windows-installer");
const publication = workflow("desktop-update-publish");
const privateKeyName = "WINDOWS_POLICY_UPDATE_PRIVATE_KEY";
const v3PrivateKeyName = "WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY";
const releaseKeyFixture = "official-windows-key-never-pass-outside-lane";
const v3KeyFixture = "v3-windows-key-never-pass-outside-lane";
const releasePublisher = "./.github/workflows/desktop-update-publish.yml";
const policyConfiguration = JSON.stringify({ mode: "windows-policy" });
const normalBuild = "build-windows-installer";
const v3Build = "build-windows-v3-installer";
const v3Version = "0.5.407";
const updateBase = "https://modelscope.cn/datasets/sunjh2222/lazymind-updates/resolve/master/updates/";
const v3Base = updateBase + "windows-policy-validation/v3/";
const privateKeySteps = workflow => Object.entries(workflow.jobs).flatMap(([job, definition]) =>
  (definition.steps ?? []).filter(step => [privateKeyName, v3PrivateKeyName].some(key => JSON.stringify(step.env ?? {}).includes(key)))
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
    inputs: { update_track: "tag", enable_updates: true, unsigned_update_test: false, use_current_run: true, platform: "windows",
      publish_run_id: "", publish_from_version: "", windows_v3_run_id: "", windows_v3_from_version: "" },
    runner: { os: runnerOS, arch: "X64" },
    matrix: { platform: "windows" },
    vars: {
      LAZYMIND_DESKTOP_UPDATES_ENABLED: "true", LAZYMIND_DESKTOP_UPDATE_PUBLICATION_ENABLED: "true",
      LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: policyConfiguration,
      LAZYMIND_WINDOWS_POLICY_UPDATE_KEY_ID: "fixture-production-key-id",
    },
    env: { LAZYMIND_UPDATE_BUILD_CONFIG_JSON: policyConfiguration, LAZYMIND_WINDOWS_UPDATE_ENABLED: "true", LAZYMIND_WINDOWS_V3_BUILD: "false" },
    secrets: {
      [privateKeyName]: releaseKeyFixture, LAZYMIND_UPDATE_POLICY_PRIVATE_KEY: "legacy-official-key",
    },
    needs: { verify: { result: "success" } },
    cancelled: () => false, failure: () => false, success: () => true, always: () => true,
  };
}

function v3Context(overrides = {}) {
  const context = signerContext("Windows");
  Object.assign(context.github, { event_name: "workflow_dispatch", ref: "refs/heads/feat-v05-1019", ref_name: "feat-v05-1019",
    ref_type: "branch", ref_protected: false, repository: "sunjh2222/LazyMind", sha: "a".repeat(40), ...overrides });
  context.inputs.update_track = "";
  context.inputs.enable_updates = false;
  context.inputs.version = v3Version;
  context.inputs.git_ref = "";
  context.env.LAZYMIND_WINDOWS_V3_BUILD = "true";
  context.secrets[v3PrivateKeyName] = v3KeyFixture;
  context.vars.LAZYMIND_WINDOWS_TEST_UPDATE_POLICY_KEY_ID = "windows-qa-1";
  context.vars.LAZYMIND_UPDATE_BASE_URL = updateBase;
  context.vars.LAZYMIND_WINDOWS_UPDATE_MINIMUM_SYSTEM_VERSION = "10.0.22631";
  return context;
}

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
  assert.deepEqual(signers.map(signer => signer.job).sort(), [normalBuild, v3Build]);
  const sign = signers.find(signer => signer.job === normalBuild).step;
  assertProtectedSigner(windowsWorkflow.jobs[normalBuild], sign, "Windows");
  assert.match(sign.run, /windows-policy-release\.mjs/);
  assert.doesNotMatch(JSON.stringify(sign.env), /\bWIN_CSC_LINK\b|MAC_CSC_LINK/);
  const signIndex = steps.indexOf(sign);
  const stageIndex = steps.findIndex((step, index) => index > signIndex && step.run?.includes("prepare-update-release.mjs"));
  assert.ok(signIndex > 0 && stageIndex > signIndex, "the signed tree precedes immutable release staging");
  const packing = fs.readFileSync(new URL("./build-windows-x64.ps1", import.meta.url), "utf8");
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

test("only a Windows version dispatch in the original repository selects the existing test environment", () => {
  assert.equal(windowsWorkflow.on.push, undefined);
  const version = windowsWorkflow.on.workflow_dispatch?.inputs?.version;
  assert.equal(version?.type, "string");
  assert.notEqual(version.required, true);
  const normal = windowsWorkflow.jobs[normalBuild], qa = windowsWorkflow.jobs[v3Build];
  assert.ok(qa, "the manually selected version needs a build job scoped to the existing environment");
  assert.equal(qa.environment?.name ?? qa.environment, "desktop_updates_test");
  assert.equal(envValue(normal.environment, signerContext("Windows")), "desktop_windows_tag_build");
  assert.equal(envValue(normal.environment, v3Context()), "desktop_windows_branch_build");
  assert.equal(qa.steps, normal.steps, "the requested version uses the existing build steps through an alias");
  assert.equal(qa.outputs, normal.outputs, "the requested version keeps the same artifact contract");

  const dedicated = v3Context();
  assert.equal(enabled(normal, dedicated), false);
  assert.equal(enabled(qa, dedicated), true);
  assert.equal(String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_V3_BUILD, dedicated)), "true");
  assert.equal(String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_UPDATE_ENABLED, dedicated)), "true");
  const foreign = v3Context({ repository: "someone/LazyMind" });
  assert.equal(enabled(normal, foreign), false, "a requested v3 build must not fall back to ordinary publication");
  for (const context of [foreign, v3Context({ event_name: "push" }), signerContext("Windows")]) {
    assert.equal(enabled(qa, context), false, JSON.stringify(context.github));
  }
  const dispatch = v3Context();
  dispatch.inputs.version = "";
  dispatch.inputs.git_ref = "fixture-ordinary-ref";
  assert.equal(enabled(qa, dispatch), false);
  assert.equal(enabled(normal, dispatch), true, "manual git_ref remains an ordinary build without a version");
  assert.equal(String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_V3_BUILD, dispatch)), "false");
  assert.equal(String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_UPDATE_ENABLED, dispatch)), "true");
  assert.equal(enabled(normal, signerContext("Windows")), true, "Desktop Release still delegates its ordinary v* tag");
  dispatch.env.LAZYMIND_WINDOWS_V3_BUILD = "false";
  const selectedTag = v3Context({ ref: "refs/tags/test-source", ref_name: "test-source", ref_type: "tag" });
  assert.equal(enabled(qa, selectedTag), true);
  const smoke = windowsWorkflow.jobs["test-windows-installer"];
  for (const job of [qa, smoke]) {
    const checkout = job.steps.find(step => step.uses?.startsWith("actions/checkout@"));
    assert.equal(evaluate(checkout.with.ref, dedicated), dedicated.github.sha);
    assert.equal(evaluate(checkout.with.ref, selectedTag), selectedTag.github.sha);
    assert.equal(evaluate(checkout.with.ref, dispatch), dispatch.inputs.git_ref);
  }
});

test("the dedicated build signs only with the original v3 key and pins the target and version", () => {
  const qa = windowsWorkflow.jobs[v3Build];
  assert.ok(qa, "the dedicated signer job must exist");
  const context = v3Context();
  const sign = qa.steps.find(step => step.run?.includes("--key-id") && step.run?.includes("windows-policy-release.mjs"));
  assert.ok(sign && enabled(sign, context));
  assert.equal(envValue(sign.env[privateKeyName], context), v3KeyFixture);
  assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_KEY_ID, context), "windows-qa-1");
  context.vars.LAZYMIND_WINDOWS_TEST_UPDATE_POLICY_KEY_ID = "";
  assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_KEY_ID, context), "", "missing v3 key ID must not fall back to production");
  assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_KEY_ID, signerContext("Windows")), "fixture-production-key-id");
  context.secrets[v3PrivateKeyName] = "";
  assert.equal(envValue(sign.env[privateKeyName], context), "", "missing v3 key must stop signing before a production key can be used");
  assert.equal(qa.env.LAZYMIND_UPDATE_MINIMUM_SYSTEM_VERSION, undefined);
  assert.equal(evaluate(windowsWorkflow.env.LAZYMIND_UPDATE_MINIMUM_SYSTEM_VERSION, context), "10.0.22631");
  assert.equal(qa.env.LAZYMIND_PYTHON_COMPONENT_BASE_URL, undefined);
  const validate = qa.steps.find(step => step.name === "Validate update publication inputs");
  assert.ok(validate.run.includes(v3Base + "policy.json"), "validation still pins the full deployed policy URL");
  assert.match(validate.run, /LAZYMIND_PYTHON_COMPONENT_BASE_URL=[^\n]*\bbase\b[^\n]*RAG\//);
  const tag = qa.steps.find(step => step.id === "release");
  assert.equal(evaluate(tag.env.REQUESTED_VERSION, context), v3Version);
  const requestedVersion = tag.run.split("REQUESTED_REF.StartsWith('refs/tags/')")[0];
  assert.match(requestedVersion, /\$env:REQUESTED_VERSION/);
  const validation = requestedVersion.match(/-(?:c)?notmatch\s+'([^']+)'/)?.[1];
  assert.ok(validation, "the requested version is checked before ordinary tag discovery");
  const parsed = new RegExp(validation);
  assert.ok(parsed.test(v3Version));
  for (const malformed of ["v0.5.407", "0.5.407-rc.1", "0.05.407", "0.5.407\nextra-output"]) {
    assert.equal(parsed.test(malformed), false, malformed);
  }
  assert.match(requestedVersion, /release_tag=v[^\n]+\$env:GITHUB_OUTPUT[\s\S]*?exit 0/);
  assert.match(tag.run, /git rev-parse "refs\/tags\/\$tag\^\{commit\}"/);
  const version = qa.steps.find(step => step.id === "version");
  assert.match(version.run, /resolve-release-version\.mjs/);
  const baseVariable = /\$\{\{\s*vars\.LAZYMIND_UPDATE_BASE_URL\s*\}\}/;
  assert.match(qa.env.LAZYMIND_UPDATE_BUILD_CONFIG_JSON, baseVariable);
  const configuration = JSON.parse(qa.env.LAZYMIND_UPDATE_BUILD_CONFIG_JSON.replace(baseVariable, context.vars.LAZYMIND_UPDATE_BASE_URL));
  const { packageVersion } = normalizeReleaseTag(`v${v3Version}`);
  const built = prepareUpdateBuildConfig({ configuration, packageVersion, platform: "windows", arch: "amd64", signingMode: "none" });
  assert.deepEqual(JSON.parse(Buffer.from(built, "base64").toString("utf8")), {
    trustDomain: "windows-policy-validation-v3", audience: "official", channel: "stable", mode: "windows-policy",
    signingIdentity: "WINDOWS_POLICY_VALIDATION", updaterProtocol: 2, policyURL: v3Base + "policy.json",
    allowedOrigins: ["https://modelscope.cn", "https://cdn-lfs-cn-1.modelscope.cn"],
    publicKeys: { "windows-qa-1": "ao5zM7JmdJR8sVdBQJ/V0eOqlOpZVO+KpLXVBusKXU8=" },
    version: "0.5.407", releaseId: "windows-amd64-0.5.407", platform: "windows", arch: "amd64",
  });
});

test("a dedicated build keeps artifacts and smoke tests off the external publication jobs", () => {
  const callers = Object.values(windowsWorkflow.jobs).filter(job => job.uses === releasePublisher);
  assert.ok(callers.every(job => !enabled(job, v3Context())), "building the package must leave the public policy alone");
  assert.deepEqual([windowsWorkflow.jobs["mirror-windows-installer"].needs].flat(), [normalBuild]);
  assert.deepEqual([windowsWorkflow.jobs["publish-windows-rag"].needs].flat(), [normalBuild]);
  const smoke = windowsWorkflow.jobs["test-windows-installer"];
  assert.deepEqual([smoke.needs].flat().sort(), [normalBuild, v3Build]);
  const download = smoke.steps.find(step => step.name === "Download the exact installer built above");
  const resolve = smoke.steps.find(step => step.id === "installer");
  const verify = smoke.steps.find(step => step.id === "verify");
  assert.ok(download && resolve && verify);
  for (const selected of [normalBuild, v3Build]) {
    const context = selected === v3Build ? v3Context() : signerContext("Windows");
    context.needs = Object.fromEntries([normalBuild, v3Build].map(job => [job, job === selected
      ? { result: "success", outputs: { artifact_name: `${job}-artifact`, installer_sha256: `${job}-hash`, update_enabled: "true", package_version: "0.5.407" } }
      : { result: "skipped", outputs: {} }]));
    assert.equal(enabled(smoke, context), true);
    assert.equal(evaluate(download.with.name, context), `${selected}-artifact`);
    assert.equal(evaluate(resolve.env.EXPECTED_SHA256, context), `${selected}-hash`);
    assert.equal(evaluate(verify.env.EXPECTED_VERSION, context), "0.5.407");
    assert.equal(evaluate(verify.env.EXPECT_WINDOWS_POLICY, context), "true");
    context.needs[selected].result = "failure";
    assert.equal(enabled(smoke, context), false);
  }
});

test("the existing Windows Installer dispatch can publish a tested v3 run without starting any build", () => {
  const dispatchInputs = windowsWorkflow.on.workflow_dispatch.inputs;
  for (const name of ["publish_run_id", "publish_from_version"]) {
    assert.equal(dispatchInputs[name]?.type, "string");
    assert.notEqual(dispatchInputs[name]?.required, true);
  }
  const caller = windowsWorkflow.jobs["publish-windows-v3"];
  assert.equal(caller?.uses, releasePublisher);
  const dispatch = v3Context();
  dispatch.needs = { "identify-windows-run": { outputs: { kind: "v3" } } };
  Object.assign(dispatch.inputs, { version: "", publish_run_id: "46566043282", publish_from_version: "0.5.406" });
  assert.equal(enabled(caller, dispatch), true);
  for (const job of [normalBuild, v3Build]) assert.equal(enabled(windowsWorkflow.jobs[job], dispatch), false, job);
  assert.equal(envValue(caller.with.platform, dispatch), "windows");
  assert.equal(envValue(caller.with.use_current_run, dispatch), false);
  assert.equal(envValue(caller.with.windows_v3_run_id, dispatch), "46566043282");
  assert.equal(envValue(caller.with.windows_v3_from_version, dispatch), "0.5.406");
  assert.deepEqual(caller.secrets, {
    WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY: "${{ secrets.WINDOWS_TEST_UPDATE_POLICY_PRIVATE_KEY }}",
    MODELSCOPE_UPDATE_TOKEN: "${{ secrets.MODELSCOPE_UPDATE_TOKEN }}",
  });

  for (const change of [{ version: v3Version }, { git_ref: "refs/heads/other" }, { publish_run_id: "" }]) {
    const invalid = { ...dispatch, inputs: { ...dispatch.inputs, ...change } };
    assert.equal(enabled(caller, invalid), false, JSON.stringify(change));
    for (const job of [normalBuild, v3Build]) assert.equal(enabled(windowsWorkflow.jobs[job], invalid), false, job);
  }
  for (const change of [
    { repository: "someone/LazyMind" }, { ref: "refs/heads/other", ref_name: "other" },
    { ref: "refs/tags/v1.2.3", ref_name: "v1.2.3", ref_type: "tag" }, { event_name: "push" },
  ]) {
    assert.equal(enabled(caller, { ...dispatch, github: { ...dispatch.github, ...change } }), false, JSON.stringify(change));
  }
  const withoutSource = { ...dispatch, inputs: { ...dispatch.inputs, publish_from_version: "" } };
  for (const job of [normalBuild, v3Build]) assert.equal(enabled(windowsWorkflow.jobs[job], withoutSource), false, job);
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

test("Windows v3 signs with the existing QA key before uploading verified components and policy", () => {
  const context = v3Context();
  Object.assign(context.inputs, { version: "", use_current_run: false, windows_v3_run_id: "46566043282", windows_v3_from_version: "0.5.406" });
  const publish = publication.jobs.publish;
  const { step: signing } = privateKeySteps(publication)[0];
  const plan = publish.steps.find(step => step.run?.includes("prepare-update-ci-plan.py"));
  const components = publish.steps.find(step => step.run?.includes("publish-python-components.py") && step.run?.includes("--windows-v3"));
  const policy = publish.steps.find(step => step.run?.includes("publish-desktop-update.py"));
  for (const step of [plan, signing, components, policy]) assert.ok(step && enabled(step, context));
  for (const [before, after] of [[plan, signing], [signing, components], [components, policy]]) {
    assert.ok(publish.steps.indexOf(before) < publish.steps.indexOf(after));
  }
  assert.match(plan.run, /--windows-v3-source-version/);
  assert.match(plan.run, /cmp[^\n]*expected-policy-sha256/);
  assert.match(components.run, /cmp[^\n]*publication\/components\/python-components\.json/);
  assert.match(policy.run, /--expected-policy-sha256/);
  assert.equal(envValue(signing.env.UPDATE_PRIVATE_KEY, context), v3KeyFixture);
  assert.equal(envValue(signing.env.UPDATE_KEY_ID, context), "windows-qa-1");
  context.secrets[v3PrivateKeyName] = "";
  assert.equal(envValue(signing.env.UPDATE_PRIVATE_KEY, context), "", "missing QA key must never fall back to another signer");
});

test("a Windows policy release still runs native format verification and the installed A-to-B smoke", () => {
  const configuration = JSON.stringify({ mode: "windows-policy" });
  const context = {
    github: { event_name: "push", ref_type: "tag", ref_protected: true },
    inputs: { update_track: "tag", use_current_run: true, platform: "windows", unsigned_update_test: false },
    matrix: { platform: "windows" },
    vars: { LAZYMIND_WINDOWS_UPDATE_CONFIG_JSON: configuration },
  };
  const verify = publication.jobs.verify;
  assert.equal(enabled(verify, context), true);
  assert.deepEqual(evaluate(verify.strategy.matrix.platform, context), ["windows"]);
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

  const plan = publication.jobs.plan_installed_upgrade;
  assert.deepEqual([plan.needs].flat(), ["publish"]);
  const upgrade = publication.jobs.test_installed_upgrade;
  assert.deepEqual([upgrade.needs].flat(), ["plan_installed_upgrade"]);
  const follow = { ...context, needs: { plan_installed_upgrade: { outputs: { lanes: '[{"platform":"windows"}]' } } } };
  assert.equal(enabled(upgrade, follow), true);
  const smoke = upgrade.steps.find(step => step.run?.includes("run-published-upgrade-smoke.py run"));
  assert.ok(smoke && enabled(smoke, follow));
  assert.notEqual(smoke["continue-on-error"], true);
  assert.equal(evaluate(smoke.env.SMOKE_PUBLIC_CONFIG, follow), configuration);
});

test("configured branch workflows use the ordinary installer for explicit versions and select only the branch key", () => {
  const ctx = v3Context({ repository: "fixture/LazyMind", ref: "refs/heads/feat-b", ref_name: "feat-b" });
  ctx.vars.LAZYMIND_WINDOWS_BRANCH_UPDATE_CONFIG_JSON = policyConfiguration;
  ctx.env.LAZYMIND_WINDOWS_V3_BUILD = "false";
  ctx.steps.release.outputs.is_tag = "false";
  const normal = windowsWorkflow.jobs[normalBuild];
  assert.equal(enabled(normal, ctx), true);
  assert.equal(enabled(windowsWorkflow.jobs[v3Build], ctx), false);
  const sign = normal.steps.find(s => s.name === "Sign the final Windows installed manifest");
  ctx.secrets.WINDOWS_BRANCH_UPDATE_POLICY_PRIVATE_KEY = "branch fixture";
  assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_PRIVATE_KEY, ctx), "branch fixture");
});

test("existing Windows test signer only seals this fork's dispatched checkout", () => {
  const job = windowsWorkflow.jobs[normalBuild];
  const checkout = job.steps.find(s => s.name === "Checkout");
  const sign = job.steps.find(s => s.name === "Sign the final Windows installed manifest");
  const base = v3Context();
  base.vars.LAZYMIND_WINDOWS_TEST_UPDATE_CONFIG_JSON = JSON.stringify({ mode: "official" });
  base.inputs.version = "";
  base.steps.release.outputs.is_tag = "false";
  for (const [ref, repository, allowed] of [["", "sunjh2222/LazyMind", true], [base.github.sha, "sunjh2222/LazyMind", true],
    ["refs/heads/unrelated", "sunjh2222/LazyMind", false], ["", "fixture/LazyMind", false]]) {
    const ctx = { ...base, inputs: { ...base.inputs, git_ref: ref }, github: { ...base.github, repository }, env: { ...base.env, LAZYMIND_WINDOWS_V3_BUILD: "false" } };
    ctx.env.LAZYMIND_WINDOWS_EXISTING_BRANCH_SIGNER = String(evaluate(windowsWorkflow.env.LAZYMIND_WINDOWS_EXISTING_BRANCH_SIGNER, ctx));
    assert.equal(evaluate(job.environment, ctx) === "desktop_updates_test", allowed);
    assert.equal(envValue(sign.env.WINDOWS_POLICY_UPDATE_PRIVATE_KEY, ctx) === v3KeyFixture, allowed);
    if (allowed) assert.equal(envValue(checkout.with.ref, ctx), ctx.github.sha);
  }
});
