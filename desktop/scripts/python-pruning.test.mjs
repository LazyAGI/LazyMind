import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { runInNewContext } from "node:vm";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const electron = createRequire(new URL("../electron/package.json", import.meta.url));
const yaml = createRequire(electron.resolve("electron-builder/package.json"))("js-yaml");

function installerWorkflow(platform) {
  return yaml.load(readFileSync(path.join(root, ".github/workflows", `${platform}-installer.yml`), "utf8"));
}

test("Mac installed RAG verification handles ad-hoc and official arguments with Bash nounset", {
  skip: process.platform === "win32",
}, () => {
  const workflow = readFileSync(path.join(root, ".github/workflows/macos-installer.yml"), "utf8");
  const step = workflow.split("      - name: Verify paired RAG with installed signed Python\n")[1]
    .split("\n      - name:")[0];
  const script = step.split("        run: |\n")[1].replace(/^          /gm, "");
  for (const official of ["false", "true"]) {
    const probe = script.replaceAll("${{ steps.release.outputs.official_release }}", official)
      .replace('"${runtime}/deps/python/algorithm/bin/python"', "printf '%s\\n'");
    // /bin/bash is Bash 3.2 on macOS: empty arrays fail under set -u there.
    const args = execFileSync("/bin/bash", ["-c", probe], {
      env: { ...process.env, INSTALLED_APP: "/tmp/Installed App/LazyMind.app", RUNNER_TEMP: "/tmp/Runner Temp" },
      encoding: "utf8",
    }).trim().split("\n");
    const expected = ["-I", "-B", ".ci-tools/desktop/scripts/verify-python-components.py",
      "--runtime", "/tmp/Installed App/LazyMind.app/Contents/Resources/runtime",
      "--bundle-dir", "desktop/dist/python-components/darwin-arm64",
      "--report", "/tmp/Runner Temp/installed-rag-verification/report.json"];
    if (official === "true") expected.push("--require-macos-team-id");
    assert.deepEqual(args, expected);
  }
});

test("Python pruning preserves runtime helpers and Skill assets", () => {
  execFileSync(process.platform === "win32" ? "python" : "python3", [
    "-m", "unittest", "discover", "-s", "tests", "-p", "test_desktop_python_pruning.py", "-v",
  ], { cwd: root, stdio: "pipe" });
});

test("Mac pruning retains functional gates without the verbose size audit", () => {
  const source = readFileSync(path.join(root, "desktop/scripts/build-darwin-arm64.sh"), "utf8");
  const workflow = readFileSync(path.join(root, ".github/workflows/macos-installer.yml"), "utf8");
  const rag = source.indexOf("install rag");
  assert.ok(rag >= 0 && source.indexOf("prune-python-runtime.py") > rag);
  assert.match(source, /LAZYMIND_DESKTOP_PRUNE_PYTHON/);
  assert.match(source, /--verify-doubao/);
  assert.doesNotMatch(source + workflow, /python-size-report/);
});

test("Windows uses stable packaging with functional gates and no size audit", () => {
  const source = readFileSync(path.join(root, "desktop/scripts/build-windows-x64.ps1"), "utf8");
  const workflow = readFileSync(path.join(root, ".github/workflows/windows-installer.yml"), "utf8");
  for (const [key, value] of [["DEFER_HISTORY", "true"], ["DEFER_PYTHON", "true"], ["PRUNE_PYTHON", "true"], ["SHARE_PYTHON", "false"]]) {
    assert.ok(source.includes(`$env:LAZYMIND_DESKTOP_${key} = '${value}'`));
    assert.ok(workflow.includes(`LAZYMIND_DESKTOP_${key}: "${value}"`));
  }
  assert.doesNotMatch(workflow, /inputs\.(defer_history|defer_python|prune_python|share_python)/);
  assert.doesNotMatch(source + workflow, /python-size-report|report-runtime-size|final-runtime-size|Get-PSDrive|share-python-dependencies/);
  const locked = source.indexOf("windows-amd64-requirements.lock");
  const prune = source.indexOf("prune-python-runtime.py");
  const split = source.indexOf("build-python-components.py");
  assert.ok(locked >= 0 && locked < prune && prune < split);
  assert.match(source.slice(prune, split), /'--apply'/);
  assert.match(source.slice(prune, split), /'--verify-doubao'/);
  assert.match(source, /--require-windows-milvus-patch/);
  assert.match(workflow, /windows-python-components/);
});

test("RAG publication uses ModelScope without advertising an unpublished HF mirror", () => {
  for (const platform of ["macos", "windows"]) {
    const workflow = installerWorkflow(platform);
    assert.equal(workflow.env.LAZYMIND_MS_COMPONENT_REPO, "${{ vars.LAZYMIND_MS_COMPONENT_REPO || 'CarlosShaoting/lazymind-cst' }}");
    const rag = workflow.jobs[`publish-${platform}-rag`];
    const upload = rag.steps.find(step => step.run?.includes("publish-python-components.py"));
    assert.doesNotMatch(JSON.stringify(rag), /Realease/);
    assert.deepEqual(rag.strategy.matrix.host, ["ms", "hf"]);
    assert.equal(rag.strategy["fail-fast"], false);
    const [, expression] = upload.env.UPLOAD_TOKEN.match(/^\$\{\{\s*([\s\S]+?)\s*\}\}$/);
    const tokens = { MODELSCOPE_API_TOKEN: "ms-test", MODELSCOPE_UPDATE_TOKEN: "update-test", HF_TOKEN: "hf-test" };
    const select = (host, secrets) => runInNewContext(expression, { matrix: { host }, secrets }) || "";
    assert.equal(select("ms", tokens), "ms-test");
    assert.equal(select("hf", tokens), "hf-test");
    assert.equal(select("ms", { HF_TOKEN: "hf-test" }), "");
    assert.equal(select("hf", { MODELSCOPE_API_TOKEN: "ms-test", MODELSCOPE_UPDATE_TOKEN: "update-test" }), "");
    if (platform === "windows") assert.equal(select("ms", { MODELSCOPE_UPDATE_TOKEN: "update-test" }), "update-test");
    assert.match(upload.run, /--host "\$\{MIRROR_HOST\}"/);
    if (platform === "macos") {
      assert.equal(rag["runs-on"], "ubuntu-latest");
      const build = workflow.jobs["build-macos-installer"];
      const verifier = build.steps.find(step => step.id === "native_rag");
      assert.match(verifier.run, /codesign --verify --deep --strict/);
      assert.match(verifier.run, /python3 -I \.ci-tools\/desktop\/scripts\/verify-macos-publication\.py/);
      assert.match(verifier.env.DMG, /steps\.test_artifact\.outputs\.path/);
      assert.match(build.outputs.verified_component_catalog, /steps\.native_rag\.outputs\.catalog_sha256/);
      for (const job of [build, rag]) {
        const tools = job.steps.find(step => step.uses?.startsWith("actions/checkout@") && step.with?.path === ".ci-tools");
        assert.equal(tools.with.ref, "${{ github.sha }}");
        assert.equal(tools.with["persist-credentials"], false);
      }
      assert.ok(!rag.steps.some(step => step.with?.path === "installer-for-signatures"));
      assert.match(upload.run, /python -I \.ci-tools\/desktop\/scripts\/publish-python-components\.py/);
      assert.match(upload.run, /--verified-macos-catalog-sha256/);
      assert.ok(upload.run.indexOf('Missing macOS catalog digest') < upload.run.indexOf('No token'));
      assert.match(upload.run, /signing_mode=adhoc/);
      assert.doesNotMatch(rag.if, /official_release == 'true'/);
    }
  }
});

test("RAG publishes tag metadata to ModelScope and verifies Mac signatures before publishing", () => {
  for (const filename of ["macos-installer.yml", "windows-installer.yml"]) {
    const workflow = readFileSync(path.join(root, ".github/workflows", filename), "utf8");
    assert.match(workflow, /MODELSCOPE_API_TOKEN:/);
    assert.match(workflow, /LAZYMIND_MS_COMPONENT_REPO/);
    assert.match(workflow, /publish-python-components\.py/);
    assert.match(workflow, /--directory desktop\/dist\/python-components\//);
  }
  const mac = readFileSync(path.join(root, ".github/workflows/macos-installer.yml"), "utf8");
  assert.match(mac, /verify-macos-publication\.py[\s\S]*publish-macos-rag:[\s\S]*--verified-macos-catalog-sha256/);
  assert.match(mac, /--require-macos-team-id/);
});

test("Installer mirrors and RAG publication cannot block artifact download or installation tests", () => {
  for (const platform of ["macos", "windows"]) {
    const { jobs } = installerWorkflow(platform);
    const build = jobs[`build-${platform}-installer`];
    assert.doesNotMatch(JSON.stringify(build), /publish-python-components\.py|publish-installer-mirror\.py|MODELSCOPE_(?:API|UPDATE)_TOKEN/);
    assert.ok(build.steps.some(step => step.uses?.startsWith("actions/upload-artifact@") && step.with.archive === false));
    const testJob = jobs[`test-${platform}-installer`];
    if (platform === "windows") assert.deepEqual([testJob.needs].flat(), [`build-${platform}-installer`]);
    else assert.equal(testJob, undefined);
    const mirror = jobs[`mirror-${platform}-installer`];
    assert.deepEqual(mirror.strategy.matrix.host, ["ms", "hf"]);
    assert.equal(mirror.strategy["fail-fast"], false);
    const upload = mirror.steps.find(step => step.name === "Upload installer to Realease");
    assert.match(upload.env.UPLOAD_TOKEN, /secrets\[matrix.host/);
    if (platform === "macos") {
      const at = id => build.steps.findIndex(step => step.id === id);
      const cleanup = build.steps.findIndex(step => step.name === "Verify packaged runtime cleanup after artifact upload");
      assert.ok(at("upload_final") < cleanup && at("upload_development") < cleanup && cleanup < at("install"));
      assert.ok(build.steps.some(step => step.run?.includes("--bundle-dir desktop/dist/python-components/darwin-arm64")));
    }
  }
  execFileSync(process.platform === "win32" ? "python" : "python3", [
    "-m", "unittest", "discover", "-s", "tests", "-p", "test_desktop_installer_mirrors.py", "-v",
  ], { cwd: root, stdio: "pipe" });
});

test("RAG online catalogs and publication fail-closed gates", () => {
  execFileSync(process.platform === "win32" ? "python" : "python3", [
    "-m", "unittest", "discover", "-s", "tests", "-p", "test_desktop_component_publication.py", "-v",
  ], { cwd: root, stdio: "pipe" });
});
