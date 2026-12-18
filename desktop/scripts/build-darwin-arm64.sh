#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ARCH="${LAZYMIND_DESKTOP_MAC_ARCH:-arm64}"
case "${TARGET_ARCH}" in
  arm64) HOST_ARCH=arm64; GO_ARCH=arm64; ELECTRON_ARCH=arm64; MAC_OUT=mac-arm64 ;;
  x64) HOST_ARCH=x86_64; GO_ARCH=amd64; ELECTRON_ARCH=x64; MAC_OUT=mac ;;
  *) echo "Unsupported Mac target: ${TARGET_ARCH}" >&2; exit 2 ;;
esac
if [[ "$(uname -s)" != Darwin || "$(uname -m)" != "${HOST_ARCH}" || "$(node -p process.arch)" != "${ELECTRON_ARCH}" ]]; then
  echo "Build on a native ${HOST_ARCH} Mac with matching Node; cross-architecture/Rosetta builds are unsupported" >&2
  exit 2
fi
if [[ "$(sysctl -in sysctl.proc_translated 2>/dev/null || true)" == 1 ]]; then
  echo "Run in a native terminal, not Rosetta" >&2; exit 2
fi
BUILD_ROOT="${ROOT}/desktop/build/darwin-${TARGET_ARCH}"
RUNTIME_ROOT="${BUILD_ROOT}/runtime"
DESKTOP_LAUNCHER="${BUILD_ROOT}/lazymind-desktop-launcher"
DIST_ROOT="${ROOT}/desktop/dist"
APP_ICON="${ROOT}/desktop/electron/assets/LazyMind.icns"
PACKAGE_KIND="${LAZYMIND_DESKTOP_PACKAGE_KIND:-zip}"
SIGNING_MODE="${LAZYMIND_DESKTOP_SIGNING_MODE:-adhoc}"
LAZYLLM_VERSION="${LAZYMIND_LAZYLLM_VERSION:-$(tr -d '[:space:]' < "${ROOT}/LAZYLLM_VERSION")}"
RELEASE_BUILD="${LAZYMIND_RELEASE_BUILD:-false}"
FEISHU_CLI_RELEASE="${ROOT}/backend/core/providerconnection/feishu-cli-release.json"
GITHUB_CLI_RELEASE="${ROOT}/backend/auth-service/github-cli-release.json"

GO_BIN="${GO:-go}"
# Go 1.26.0/1.26.1 can panic in arm64.gensymlate when linking the CGO Core.
# Keep CGO (Keychain support) and switch only affected toolchains for this build.
# https://github.com/golang/go/issues/78239
case "$("${GO_BIN}" env GOVERSION)" in
  go1.26.0|go1.26.1)
    export GOTOOLCHAIN=go1.26.5
    echo "==> Using Go 1.26.5 to avoid the macOS ARM64 linker regression"
    ;;
esac
if [[ "$("${GO_BIN}" env GOHOSTARCH)" != "${GO_ARCH}" || "$("${GO_BIN}" env GOARCH)" != "${GO_ARCH}" || "$("${GO_BIN}" env GOOS)" != darwin ]]; then
  echo "Go host and target must match darwin/${GO_ARCH}" >&2; exit 2
fi
PNPM_BIN="${PNPM:-pnpm}"
UV_BIN="${UV:-uv}"
GO_BUILD_FLAGS=(-trimpath -buildvcs=false -ldflags="-s -w")
GO_INSTALL_FLAGS=(-trimpath -ldflags="-s -w")

# Xcode 16.3 on macos-15 and the local Command Line Tools share SDK 15.4.
if [[ -d /Applications/Xcode_16.3.app/Contents/Developer ]]; then
  export DEVELOPER_DIR=/Applications/Xcode_16.3.app/Contents/Developer
fi
if ! macos_sdk="$(xcrun --sdk macosx15.4 --show-sdk-path 2>/dev/null)"; then
  macos_sdk="$(xcrun --sdk macosx --show-sdk-path)"
  echo "macOS SDK 15.4 unavailable, using ${macos_sdk}" >&2
fi
export SDKROOT="${macos_sdk}"
export MACOSX_DEPLOYMENT_TARGET=14.0
# Include the target in Go's cgo cache key as well as the final link.
export CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -mmacosx-version-min=${MACOSX_DEPLOYMENT_TARGET}"
export CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} -mmacosx-version-min=${MACOSX_DEPLOYMENT_TARGET}"
echo "==> Building for macOS ${MACOSX_DEPLOYMENT_TARGET} with ${SDKROOT}"

UNSIGNED_TEST_GO_FLAGS=()
MANAGER_PROFILE_FLAGS=()
CORE_LDFLAGS="-s -w"
APP_NAME="LazyMind"
if [[ -f "${ROOT}/desktop/scripts/.unsigned-update-test.local.json" ]]; then
  if [[ "${SIGNING_MODE}" != "adhoc" || "${PACKAGE_KIND}" != "zip" || "${RELEASE_BUILD}" == "true" || -n "${LAZYMIND_CLOUD_BASE_URL:-}" ]]; then
    echo "Invalid isolated unsigned update test build options" >&2
    exit 2
  fi
  UNSIGNED_TEST_GO_FLAGS=(-tags=lazymind_unsigned_test)
  MANAGER_PROFILE_FLAGS=("${UNSIGNED_TEST_GO_FLAGS[@]}")
  if node -e 'const build = require(process.argv[1]); process.exit(build.sharedInstallerTrack(build.readUnsignedTestBuildConfig()) ? 0 : 1)' "${ROOT}/desktop/scripts/unsigned-update-build.cjs"; then
    MANAGER_PROFILE_FLAGS=(-tags=lazymind_unsigned_test,lazymind_shared_manager)
  fi
fi

: "${ELECTRON_CACHE:=${HOME}/Library/Caches/electron}"
: "${ELECTRON_BUILDER_CACHE:=${HOME}/Library/Caches/electron-builder}"
export ELECTRON_CACHE
export ELECTRON_BUILDER_CACHE
export PYTHONDONTWRITEBYTECODE=1

case "${PACKAGE_KIND}" in
  zip|dmg) ;;
  *)
    echo "LAZYMIND_DESKTOP_PACKAGE_KIND must be zip or dmg, got: ${PACKAGE_KIND}" >&2
    exit 2
    ;;
esac
case "${SIGNING_MODE}" in
  adhoc|developer-id|none) ;;
  *)
    echo "LAZYMIND_DESKTOP_SIGNING_MODE must be adhoc, developer-id, or none, got: ${SIGNING_MODE}" >&2
    exit 2
    ;;
esac
if [[ "${PACKAGE_KIND}" == "dmg" && "${SIGNING_MODE}" == "none" ]]; then
  echo "Refusing to create an unsigned distribution DMG" >&2
  exit 2
fi

remove_generated_path() {
  local target="$1"
  if [[ -e "${target}" ]]; then
    chflags -R nouchg,noschg,nohidden "${target}" 2>/dev/null || true
    xattr -cr "${target}" 2>/dev/null || true
    find "${target}" -type d -exec chmod u+rwx {} + 2>/dev/null || true
    find "${target}" -type f -exec chmod u+rw {} + 2>/dev/null || true
    find "${target}" -name ".DS_Store" -exec rm -f {} + 2>/dev/null || true
    chmod -R u+w "${target}" 2>/dev/null || true
    rm -rf "${target}"
  fi
}

install_github_cli() {
  local release_values version archive_sha256 archive unpacked package
  release_values="$(node -e 'const r = require(process.argv[1]); console.log([r.version, r.archive_sha256[process.argv[2]]].join("\t"))' "${GITHUB_CLI_RELEASE}" "darwin-${GO_ARCH}")"
  IFS=$'\t' read -r version archive_sha256 <<< "${release_values}"
  archive="${BUILD_ROOT}/gh_${version}_macOS_${GO_ARCH}.zip"
  unpacked="$(mktemp -d "${BUILD_ROOT}/gh.XXXXXX")"
  curl --fail --location --retry 3 \
    "https://github.com/cli/cli/releases/download/v${version}/gh_${version}_macOS_${GO_ARCH}.zip" \
    --output "${archive}"
  echo "${archive_sha256}  ${archive}" | shasum -a 256 --check
  unzip -q "${archive}" -d "${unpacked}"
  package="${unpacked}/gh_${version}_macOS_${GO_ARCH}"
  if ! file -b "${package}/bin/gh" | grep -q "${HOST_ARCH}"; then
    echo "GitHub CLI does not match ${HOST_ARCH}" >&2; exit 1
  fi
  install -m 0755 "${package}/bin/gh" "${RUNTIME_ROOT}/bin/gh"
  shasum -a 256 "${RUNTIME_ROOT}/bin/gh" | awk '{print $1}' > "${RUNTIME_ROOT}/bin/gh.sha256"
  mkdir -p "${RUNTIME_ROOT}/licenses/gh"
  install -m 0644 "${package}/LICENSE" "${RUNTIME_ROOT}/licenses/gh/LICENSE"
  rm -rf "${unpacked}"
}

install_feishu_cli() {
  local release_values
  release_values="$(node -e 'const r = require(process.argv[1]); console.log([r.version, r.archive_sha256[process.argv[2]], r.license_sha256].join("\t"))' "${FEISHU_CLI_RELEASE}" "darwin-${GO_ARCH}")"
  local version archive_sha256 license_sha256
  IFS=$'\t' read -r version archive_sha256 license_sha256 <<< "${release_values}"
  echo "==> Installing verified Feishu CLI ${version}"
  local archive="${BUILD_ROOT}/lark-cli-${version}-darwin-${GO_ARCH}.tar.gz"
  local unpacked
  unpacked="$(mktemp -d "${BUILD_ROOT}/lark-cli.XXXXXX")"
  curl --fail --location --retry 3 \
    "https://github.com/larksuite/cli/releases/download/v${version}/lark-cli-${version}-darwin-${GO_ARCH}.tar.gz" \
    --output "${archive}"
  echo "${archive_sha256}  ${archive}" | shasum -a 256 --check
  tar -xzf "${archive}" -C "${unpacked}"
  local binary
  binary="$(find "${unpacked}" -type f -name lark-cli -print -quit)"
  if [[ -z "${binary}" ]]; then
    echo "Official Feishu CLI archive did not contain lark-cli" >&2
    exit 1
  fi
  if ! file -b "${binary}" | grep -q "${HOST_ARCH}"; then
    echo "Feishu CLI does not match ${HOST_ARCH}" >&2; exit 1
  fi
  install -m 0755 "${binary}" "${RUNTIME_ROOT}/bin/lark-cli"
  shasum -a 256 "${RUNTIME_ROOT}/bin/lark-cli" | awk '{print $1}' > "${RUNTIME_ROOT}/bin/lark-cli.sha256"
  mkdir -p "${RUNTIME_ROOT}/licenses/lark-cli"
  curl --fail --location --retry 3 \
    "https://raw.githubusercontent.com/larksuite/cli/v${version}/LICENSE" \
    --output "${RUNTIME_ROOT}/licenses/lark-cli/LICENSE"
  echo "${license_sha256}  ${RUNTIME_ROOT}/licenses/lark-cli/LICENSE" | shasum -a 256 --check
  rm -rf "${unpacked}"
}

make_internal_symlinks_relative() {
  local root="$1"
  find "${root}" -type l -print | while IFS= read -r link; do
    local target
    target="$(readlink "${link}")"
    case "${target}" in
      "${root}/"*)
        local relative_target
        relative_target="$(
          node -e 'const path = require("path"); const [link, target] = process.argv.slice(-2); console.log(path.relative(path.dirname(link), target) || ".")' \
            "${link}" \
            "${target}"
        )"
        ln -snf "${relative_target}" "${link}"
        ;;
    esac
  done
}
make_python_venv_relocatable() {
  local venv_root="$1"
  local bundled_python="$2"
  local python_link="${venv_root}/bin/python"
  local relative_python
  local relative_home
  relative_python="$(node -e 'const path = require("path"); console.log(path.relative(process.argv[1], process.argv[2]))' \
    "${venv_root}/bin" "${bundled_python}")"
  relative_home="$(node -e 'const path = require("path"); console.log(path.relative(process.argv[1], path.dirname(process.argv[2])))' \
    "${venv_root}/bin" "${bundled_python}")"
  ln -snf "${relative_python}" "${python_link}"
  node -e '
    const fs = require("fs");
    const [configPath, relativeHome] = process.argv.slice(1);
    const config = fs.readFileSync(configPath, "utf8");
    if (!/^home = .*$/m.test(config)) throw new Error(`missing home entry in ${configPath}`);
    fs.writeFileSync(configPath, config.replace(/^home = .*$/m, `home = ${relativeHome}`));
  ' "${venv_root}/pyvenv.cfg" "${relative_home}"
}

assert_no_absolute_symlinks() {
  local root="$1"
  local failed=0
  while IFS= read -r link; do
    local target
    target="$(readlink "${link}")"
    if [[ "${target}" == /* ]]; then
      echo "Absolute symlink cannot be packaged in the macOS app: ${link} -> ${target}" >&2
      failed=1
    fi
  done < <(find "${root}" -type l -print)
  (( failed == 0 ))
}


assert_desktop_runtime_app() {
  local app_root="$1"
  local frontend_dist="${app_root}/frontend/dist/index.html"
  local repo_marker="${app_root}/Makefile"
  local lazyllm_source="${app_root}/algorithm/lazyllm/lazyllm"
  if [[ ! -f "${frontend_dist}" ]]; then
    echo "desktop frontend dist is required: ${frontend_dist}" >&2
    exit 1
  fi
  if [[ ! -f "${repo_marker}" ]]; then
    echo "desktop runtime repo marker is required: ${repo_marker}" >&2
    exit 1
  fi
  if [[ "${RELEASE_BUILD}" != "true" && ! -d "${lazyllm_source}" ]]; then
    echo "bundled LazyLLM source is required for local builds: ${lazyllm_source}" >&2
    exit 1
  fi
}

verify_runtime_code_signatures() {
  local runtime_root="$1"
  local checked=0
  local failed=0

  while IFS= read -r -d '' candidate; do
    if ! file -b "${candidate}" | grep -q "Mach-O"; then
      continue
    fi
    checked=$((checked + 1))
    if ! codesign --verify --strict "${candidate}"; then
      echo "Invalid embedded runtime signature: ${candidate}" >&2
      failed=$((failed + 1))
    fi
  done < <(
    find "${runtime_root}" -type f \
      \( -name "*.so" -o -name "*.dylib" -o -perm -111 \) -print0
  )

  echo "Verified ${checked} embedded runtime Mach-O signatures"
  if (( failed > 0 )); then
    echo "${failed} embedded runtime signatures failed verification" >&2
    return 1
  fi
}

prune_runtime_app() {
  local app_root="$1"
  if [[ -d "${app_root}/frontend" ]]; then
    find "${app_root}/frontend" -mindepth 1 -maxdepth 1 ! -name "dist" -exec rm -rf {} +
  fi
  # Developer-local virtualenvs must not ship inside the app bundle; absolute
  # interpreter symlinks break macOS sealed-resource verification.
  find "${app_root}" -type d \( -name ".venv" -o -name ".venv-test" \) -prune -exec rm -rf {} +
  if [[ "${RELEASE_BUILD}" == "true" ]]; then
    remove_generated_path "${app_root}/algorithm/lazyllm"
  else
    remove_generated_path "${app_root}/algorithm/lazyllm/docs"
    remove_generated_path "${app_root}/algorithm/lazyllm/Tutorial"
  fi
  remove_generated_path "${app_root}/output"
  remove_generated_path "${app_root}/outputs"
  remove_generated_path "${app_root}/skills/.runtime"
  remove_generated_path "${app_root}/skills/research"
  remove_generated_path "${app_root}/skills/review"
  remove_generated_path "${app_root}/skills/search"
  remove_generated_path "${app_root}/backend/core/core"
  # The packaged Core binary embeds these dictionaries. Keep their notices.
  remove_generated_path "${app_root}/backend/core/vocabulary/dictionary_data/ecdict-common.json.gz"
  remove_generated_path "${app_root}/backend/core/vocabulary/dictionary_data/freedict-eng-zho.json.gz"
}

mkdir -p \
  "${RUNTIME_ROOT}/bin" \
  "${RUNTIME_ROOT}/app" \
  "${RUNTIME_ROOT}/runtimes/python" \
  "${RUNTIME_ROOT}/runtimes/node" \
  "${RUNTIME_ROOT}/deps/python" \
  "${RUNTIME_ROOT}/deps/node" \
  "${RUNTIME_ROOT}/licenses" \
  "${ELECTRON_CACHE}" \
  "${ELECTRON_BUILDER_CACHE}"

install_feishu_cli
install_github_cli

echo "==> Building Workflow Connector packages"
(cd "${ROOT}/integrations/codex-workflow" && "${PNPM_BIN}" install --frozen-lockfile && "${PNPM_BIN}" run build)
(cd "${ROOT}/integrations/workbuddy-workflow/connector" && "${PNPM_BIN}" install --frozen-lockfile && "${PNPM_BIN}" run build)
(cd "${ROOT}/integrations/dsh-workflow" && "${PNPM_BIN}" install --frozen-lockfile && "${PNPM_BIN}" run bundle && "${PNPM_BIN}" run stage-connectors "${RUNTIME_ROOT}/bin")

echo "==> Building Go desktop runtime binaries"
UPDATE_BUILD_CONFIG="$(node "${ROOT}/desktop/scripts/prepare-update-build-config.mjs" --platform darwin --arch "${GO_ARCH}" --signing-mode "${SIGNING_MODE}" --package "${ROOT}/desktop/electron/package.json")"
(cd "${ROOT}/backend/feishu-credential-helper" && "${GO_BIN}" build ${GO_BUILD_FLAGS[@]+"${GO_BUILD_FLAGS[@]}"} -mod=readonly -o "${RUNTIME_ROOT}/bin/feishu-credential-helper" .)
shasum -a 256 "${RUNTIME_ROOT}/bin/feishu-credential-helper" | awk '{print $1}' > "${RUNTIME_ROOT}/bin/feishu-credential-helper.sha256"
(cd "${ROOT}/local/local-runtime-manager" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" ${UNSIGNED_TEST_GO_FLAGS[@]+"${UNSIGNED_TEST_GO_FLAGS[@]}"} -o "${DESKTOP_LAUNCHER}" ./cmd/desktop-launcher)
(cd "${ROOT}/local/local-runtime-manager" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" ${MANAGER_PROFILE_FLAGS[@]+"${MANAGER_PROFILE_FLAGS[@]}"} -o "${RUNTIME_ROOT}/bin/local-runtime-manager" .)
(cd "${ROOT}/local/local-runtime-manager" && "${GO_BIN}" build -trimpath -buildvcs=false ${UNSIGNED_TEST_GO_FLAGS[@]+"${UNSIGNED_TEST_GO_FLAGS[@]}"} -ldflags="-s -w -X main.embeddedConfig=${UPDATE_BUILD_CONFIG}" -o "${RUNTIME_ROOT}/bin/lazymind-update-helper" ./cmd/update-helper)
"${RUNTIME_ROOT}/bin/lazymind-update-helper" config >/dev/null
if [[ -f "${ROOT}/desktop/scripts/.unsigned-update-test.local.json" ]]; then
  (cd "${ROOT}/local/local-runtime-manager" && "${GO_BIN}" build -trimpath -buildvcs=false -tags=lazymind_unsigned_test -ldflags="-s -w -X main.embeddedConfig=${UPDATE_BUILD_CONFIG}" -o "${RUNTIME_ROOT}/bin/unsigned-update-helper" ./cmd/unsigned-update-helper)
fi
(cd "${ROOT}/local/lazymind-cli" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" -o "${RUNTIME_ROOT}/bin/lazymind" ./cmd/lazymind)
(cd "${ROOT}/local/local-proxy" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" -o "${RUNTIME_ROOT}/bin/local-proxy" ./cmd/local-proxy)
(cd "${ROOT}/backend/core" && "${GO_BIN}" build -trimpath -buildvcs=false -ldflags="${CORE_LDFLAGS}" -o "${RUNTIME_ROOT}/bin/core" .)
(cd "${ROOT}/backend/scan-control-plane" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" -o "${RUNTIME_ROOT}/bin/scan-control-plane" ./cmd/scan-control-plane)
(cd "${ROOT}/backend/file-watcher" && "${GO_BIN}" build "${GO_BUILD_FLAGS[@]}" -o "${RUNTIME_ROOT}/bin/file-watcher" ./cmd/main.go)
# The upstream update check writes a probe inside the app during startup verification.
# Pin Version too: otherwise Process Compose's init re-enables CheckForUpdates.
PROCESS_COMPOSE_VERSION=v1.116.0
GOBIN="${RUNTIME_ROOT}/bin" "${GO_BIN}" install -trimpath \
  -ldflags="-s -w -X github.com/f1bonacc1/process-compose/src/config.Version=${PROCESS_COMPOSE_VERSION} \
    -X github.com/f1bonacc1/process-compose/src/config.CheckForUpdates=false" \
  "github.com/f1bonacc1/process-compose@${PROCESS_COMPOSE_VERSION}"
GOBIN="${RUNTIME_ROOT}/bin" "${GO_BIN}" install "${GO_INSTALL_FLAGS[@]}" github.com/caddyserver/caddy/v2/cmd/caddy@v2.10.2

echo "==> Building frontend desktop dist"
(cd "${ROOT}/frontend" && CI=true VITE_LAZYMIND_MODE=desktop "${PNPM_BIN}" install --frozen-lockfile --prefer-offline)
(cd "${ROOT}/frontend" && VITE_LAZYMIND_MODE=desktop "${PNPM_BIN}" build)

if [[ "${RELEASE_BUILD}" != "true" && ! -d "${ROOT}/algorithm/lazyllm/lazyllm" ]]; then
  echo "==> Ensuring LazyLLM submodule source"
  git -C "${ROOT}" submodule update --init algorithm/lazyllm
fi

echo "==> Preparing Python runtime and venvs"
export UV_PYTHON_INSTALL_DIR="${RUNTIME_ROOT}/runtimes/python"
PYTHON_ARCH="${HOST_ARCH}"
[[ "${HOST_ARCH}" != "arm64" ]] || PYTHON_ARCH="aarch64"
"${UV_BIN}" python install --no-bin 3.11.15
PYTHON="${UV_PYTHON_INSTALL_DIR}/cpython-3.11.15-macos-${PYTHON_ARCH}-none/bin/python3.11"
if [[ ! -x "${PYTHON}" ]]; then
  echo "Bundled Python executable was not installed: ${PYTHON}" >&2
  exit 1
fi
"${PYTHON}" -c "import platform; assert platform.machine() == '${HOST_ARCH}', platform.machine()"
rm -rf "${RUNTIME_ROOT}/deps/python/auth-service"
"${UV_BIN}" venv --managed-python --no-python-downloads --relocatable --seed --link-mode copy --python "${PYTHON}" "${RUNTIME_ROOT}/deps/python/auth-service"
"${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/auth-service/bin/python" --link-mode copy --strict -r "${ROOT}/backend/auth-service/requirements.txt"
rm -rf "${RUNTIME_ROOT}/deps/python/channel-gateway"
"${UV_BIN}" venv --managed-python --no-python-downloads --relocatable --seed --link-mode copy --python "${PYTHON}" "${RUNTIME_ROOT}/deps/python/channel-gateway"
"${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/channel-gateway/bin/python" --link-mode copy --strict -r "${ROOT}/backend/channel-gateway/requirements.txt"
rm -rf "${RUNTIME_ROOT}/deps/python/algorithm"
"${UV_BIN}" venv --managed-python --no-python-downloads --relocatable --seed --link-mode copy --python "${PYTHON}" "${RUNTIME_ROOT}/deps/python/algorithm"
if [[ "${TARGET_ARCH}" == "arm64" && "${LAZYMIND_DESKTOP_DEFER_PYTHON:-true}" != "false" ]]; then
  echo "==> Installing frozen dependencies for the published Mac ARM64 RAG component"
  EFFECTIVE_COMPONENT_LOCK="${BUILD_ROOT}/darwin-arm64-requirements.lock"
  "${PYTHON}" "${ROOT}/desktop/scripts/materialize-python-component-lock.py" \
    "${ROOT}/desktop/python-components/darwin-arm64-requirements.lock" \
    "${EFFECTIVE_COMPONENT_LOCK}" "${LAZYLLM_VERSION}"
  export LAZYMIND_PYTHON_COMPONENT_LOCK="${EFFECTIVE_COMPONENT_LOCK}"
  "${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" --link-mode copy --strict \
    -r "${EFFECTIVE_COMPONENT_LOCK}" \
    -r "${ROOT}/algorithm/requirements.txt" -r "${ROOT}/algorithm/requirements-local.txt"
  "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" -c "import importlib.metadata as m; assert m.version('lazyllm') == '${LAZYLLM_VERSION}'"
else
  "${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" --link-mode copy --strict 'setuptools<81' "lazyllm==${LAZYLLM_VERSION}"
  "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" -c "import importlib.metadata as m; assert m.version('lazyllm') == '${LAZYLLM_VERSION}'"
  "${RUNTIME_ROOT}/deps/python/algorithm/bin/lazyllm" install rag
  "${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" --link-mode copy --strict -r "${ROOT}/algorithm/requirements.txt"
  "${UV_BIN}" pip install --python "${RUNTIME_ROOT}/deps/python/algorithm/bin/python" --link-mode copy --strict -r "${ROOT}/algorithm/requirements-local.txt"
fi
"${RUNTIME_ROOT}/deps/python/algorithm/bin/python" "${ROOT}/desktop/scripts/patch-reader-imports.py"
make_python_venv_relocatable "${RUNTIME_ROOT}/deps/python/auth-service" "${PYTHON}"
make_python_venv_relocatable "${RUNTIME_ROOT}/deps/python/channel-gateway" "${PYTHON}"
make_python_venv_relocatable "${RUNTIME_ROOT}/deps/python/algorithm" "${PYTHON}"
make_internal_symlinks_relative "${RUNTIME_ROOT}"
echo "==> Auditing and pruning bundled Python runtime"
python_prune_args=("${RUNTIME_ROOT}" --verify-doubao)
if [[ "${LAZYMIND_DESKTOP_PRUNE_PYTHON:-true}" == "true" ]]; then
  python_prune_args+=(--apply)
fi
"${RUNTIME_ROOT}/deps/python/algorithm/bin/python" "${ROOT}/desktop/scripts/prune-python-runtime.py" "${python_prune_args[@]}"

echo "==> Staging runtime app files"
rsync -a --delete \
  --exclude ".git" \
  --exclude "/.env" \
  --exclude "/.lazymind-local" \
  --exclude ".venv" \
  --exclude ".venv-test" \
  --exclude "/.conda" \
  --exclude "/.codex" \
  --exclude "/.claude" \
  --exclude "/.cursor" \
  --exclude "/.vscode" \
  --exclude "/.github" \
  --exclude "/.coverage" \
  --exclude "/docs" \
  --exclude "/tests" \
  --exclude "/data" \
  --exclude "/volumes" \
  --exclude "/output" \
  --exclude "/outputs" \
  --exclude "/algorithm/lazyllm/Tutorial" \
  --exclude "/local/config.env" \
  --exclude "/history-injection" \
  --exclude "/integrations/workbuddy-workflow/cdp-demo" \
  --exclude "/integrations/workbuddy-workflow/panel-demo" \
  --exclude "/integrations/workbuddy-workflow/panel" \
  --exclude "lazymind-history-injection*.zip" \
  --exclude "local/build" \
  --exclude "local/runtime" \
  --exclude "desktop/build" \
  --exclude "desktop/cache" \
  --exclude "skills/.runtime" \
  --exclude "skills/research" \
  --exclude "skills/review" \
  --exclude "skills/search" \
  --exclude "skills/featured" \
  --exclude "node_modules" \
  --exclude "test" \
  --exclude "tests" \
  --exclude "testdata" \
  --exclude "__snapshots__" \
  --exclude "*_test.go" \
  --exclude "test_*.py" \
  --exclude "*.test.js" \
  --exclude "*.test.mjs" \
  --exclude "*.test.ts" \
  --exclude "*.test.tsx" \
  --exclude "__pycache__" \
  --exclude ".pytest_cache" \
  --exclude ".ruff_cache" \
  --exclude ".codex-gocache" \
  --exclude ".codex-gomodcache" \
  --exclude ".pnpm-store" \
  --exclude ".cache" \
  --exclude "desktop/dist" \
  --exclude "/desktop/scripts/.unsigned-update-test.local.json" \
  --exclude "/frontend/src" \
  --exclude "/frontend/public" \
  --exclude "/frontend/scripts" \
  --exclude "/backend/core/core" \
  --exclude "/backend/core/vocabulary/dictionary_data/ecdict-common.json.gz" \
  --exclude "/backend/core/vocabulary/dictionary_data/freedict-eng-zho.json.gz" \
  --exclude "/README.md" \
  --exclude "/README.CN.md" \
  "${ROOT}/" "${RUNTIME_ROOT}/app/"

prune_runtime_app "${RUNTIME_ROOT}/app"
assert_desktop_runtime_app "${RUNTIME_ROOT}/app"
assert_no_absolute_symlinks "${RUNTIME_ROOT}"
node "${ROOT}/desktop/scripts/stage-pdf-font.mjs" "${RUNTIME_ROOT}"

echo "==> Materializing locked Skill previews and featured catalog"
remove_generated_path "${RUNTIME_ROOT}/builtin-skills"
BUILTIN_SKILL_BUNDLE_ARGS=(
  run ./cmd/builtin-skill-bundle
  --sources "${ROOT}/skills/builtin-sources.yaml"
  --lock "${ROOT}/skills/builtin-skills.lock.json"
  --cache "${ROOT}/desktop/cache/builtin-skills"
  --output "${RUNTIME_ROOT}/builtin-skills"
  --featured-sources "${ROOT}/skills/featured"
  --featured-output "${RUNTIME_ROOT}/featured-skills"
  --frozen-lockfile
  --catalog-only
)
(cd "${ROOT}/backend/core" && "${GO_BIN}" "${BUILTIN_SKILL_BUNDLE_ARGS[@]}")

"${RUNTIME_ROOT}/deps/python/algorithm/bin/python" "${ROOT}/desktop/scripts/stage-featured-assets.py" "${RUNTIME_ROOT}" --bundle-unpublished

echo "==> Preparing workflow example metadata (download during warmup by default)"
node "${ROOT}/desktop/scripts/stage-history-injection-package.mjs" "${RUNTIME_ROOT}"

echo "==> Downloading and staging verified Pandoc runtime"
node "${ROOT}/desktop/scripts/stage-pandoc.mjs" \
  "${RUNTIME_ROOT}" --target darwin-arm64

TRUSTED_LOCAL_MODE=false
if [[ "${LAZYMIND_TRUSTED_LOCAL_MODE:-}" == "true" ]]; then
  TRUSTED_LOCAL_MODE=true
  echo "==> Trusted local mode enabled for this desktop package"
fi
RUNTIME_MANIFEST_ARGS=(
  "${RUNTIME_ROOT}"
  --platform darwin
  --arch "${GO_ARCH}"
  --trusted-local-mode "${TRUSTED_LOCAL_MODE}"
  --build-audience "${LAZYMIND_DESKTOP_BUILD_AUDIENCE:-production}"
  --cloud-oauth-callback-mode "${LAZYMIND_CLOUD_OAUTH_CALLBACK_MODE:-direct}"
)
if [[ -n "${LAZYMIND_CLOUD_BASE_URL:-}" ]]; then
  RUNTIME_MANIFEST_ARGS+=(--cloud-base-url "${LAZYMIND_CLOUD_BASE_URL}")
fi
if [[ "${LAZYMIND_CLOUD_OAUTH_CALLBACK_MODE:-direct}" == "localhost-relay" ]]; then
  RUNTIME_MANIFEST_ARGS+=(--cloud-oauth-callback-port "${LAZYMIND_CLOUD_OAUTH_CALLBACK_PORT:-8443}")
fi
node "${ROOT}/desktop/scripts/write-runtime-manifest.mjs" "${RUNTIME_MANIFEST_ARGS[@]}"
node "${ROOT}/desktop/scripts/write-editable-ppt-dependency-config.mjs" "${RUNTIME_ROOT}"

echo "==> Packaging Electron app"
if [[ ! -f "${APP_ICON}" ]]; then
  echo "App icon not found: ${APP_ICON}" >&2
  exit 1
fi
(cd "${ROOT}/desktop/electron" && CI=true "${PNPM_BIN}" install --frozen-lockfile=false --prefer-offline)
if ! (cd "${ROOT}/desktop/electron" && node -e 'require("electron")' >/dev/null 2>&1); then
  (cd "${ROOT}/desktop/electron" && "${PNPM_BIN}" rebuild electron)
fi
remove_generated_path "${DIST_ROOT}/${MAC_OUT}/${APP_NAME}.app"
export LAZYMIND_DESKTOP_RUNTIME_STAGE="${RUNTIME_ROOT}"
export LAZYMIND_DESKTOP_OUTPUT_DIR="${DIST_ROOT}"
export LAZYMIND_DESKTOP_MAC_LAUNCHER="${DESKTOP_LAUNCHER}"
export LAZYMIND_DESKTOP_PACKAGE_KIND
export LAZYMIND_DESKTOP_SIGNING_MODE
# Electron Builder defaults to hard links on CI. CDC requires independent files in the signed app.
export USE_HARD_LINKS=false
if [[ "${PACKAGE_KIND}" == "dmg" ]]; then
  (cd "${ROOT}/desktop/electron" && "${PNPM_BIN}" run "dist:mac:${ELECTRON_ARCH}")
else
  (cd "${ROOT}/desktop/electron" && "${PNPM_BIN}" run "pack:mac:${ELECTRON_ARCH}")
fi

APP_PATH="${DIST_ROOT}/${MAC_OUT}/${APP_NAME}.app"
ZIP_PATH="${DIST_ROOT}/LazyMind-darwin-${TARGET_ARCH}.zip"
DMG_PATH="${DIST_ROOT}/LazyMind-macos-${TARGET_ARCH}.dmg"
if [[ ! -d "${APP_PATH}" ]]; then
  if [[ -d "${DIST_ROOT}/${MAC_OUT}" ]]; then
    APP_PATH="$(find "${DIST_ROOT}/${MAC_OUT}" -maxdepth 3 -type d -name "${APP_NAME}.app" -print -quit)"
  fi
fi
if [[ -d "${APP_PATH}" ]]; then
  # Builder finalizes runtime pins and seals the bundle. Re-signing here would
  # invalidate those pins and make the app differ from the already-built DMG.
  if [[ "${SIGNING_MODE}" != "none" ]]; then
    codesign --verify --deep --strict --verbose=2 "${APP_PATH}"
  fi
  if [[ "${SIGNING_MODE}" == "developer-id" ]]; then
    signature_info="$(codesign -dv --verbose=4 "${APP_PATH}" 2>&1)"
    if [[ "${signature_info}" != *"Authority=Developer ID Application:"* ]]; then
      echo "Expected a Developer ID Application signature: ${APP_PATH}" >&2
      exit 1
    fi
    verify_runtime_code_signatures "${APP_PATH}/Contents/Resources/runtime"
  fi
  if [[ "${PACKAGE_KIND}" == "zip" ]]; then
    remove_generated_path "${ZIP_PATH}"
    ditto -c -k --keepParent "${APP_PATH}" "${ZIP_PATH}"
  else
    if [[ ! -f "${DMG_PATH}" ]]; then
      echo "Expected DMG not found: ${DMG_PATH}" >&2
      exit 1
    fi
    codesign --verify --strict --verbose=2 "${DMG_PATH}"
  fi
  node "${ROOT}/desktop/scripts/report-runtime-size.mjs" "${APP_PATH}/Contents/Resources/runtime" "${BUILD_ROOT}/final-runtime-size.json" "${ZIP_PATH}" "${DMG_PATH}"
  echo "LazyMind.app: ${APP_PATH}"
  if [[ "${PACKAGE_KIND}" == "dmg" ]]; then
    echo "DMG: ${DMG_PATH}"
  else
    echo "Zip: ${ZIP_PATH}"
  fi
else
  echo "Expected app not found: ${APP_PATH}" >&2
  exit 1
fi
