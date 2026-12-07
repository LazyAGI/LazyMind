const fs = require("node:fs");
const path = require("node:path");
const http = require("node:http");
const { Readable } = require("node:stream");
const { createHash, randomBytes, timingSafeEqual } = require("node:crypto");
const { spawn: spawnProcess } = require("node:child_process");

const failure = (code, handoffStarted = false) => Object.assign(new Error(code), { code, handoffStarted });
const id = value => typeof value === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(value);
const windowsPolicyVersion = require("./windows-policy-version.js");
const { validWindowsFullDelivery } = require("./update-runtime-client");

async function verifiedFile(filename, expected, snapshot = false, cancelled = () => false) {
  let file, copy;
  try {
    if (!path.isAbsolute(filename) || !Number.isSafeInteger(expected.size) || expected.size <= 0
      || !/^[a-f0-9]{64}$/.test(expected.sha256)) throw new Error();
    if (!(await fs.promises.lstat(filename)).isFile()) throw new Error();
    file = await fs.promises.open(filename, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW || 0));
    const stat = await file.stat();
    if (!stat.isFile() || stat.size !== expected.size) throw new Error();
    if (snapshot) {
      // Create without access permissions and unlink before writing the first byte.
      // Squirrel can then read only the private copy that passed the digest check.
      const name = path.join(path.dirname(filename), ".mac-handoff-" + randomBytes(24).toString("hex"));
      copy = await fs.promises.open(name, "wx+", 0);
      await fs.promises.unlink(name);
      if ((await copy.stat()).nlink !== 0) throw failure("native_package_changed");
    }
    const sha256 = createHash("sha256"), sha512 = createHash("sha512");
    let size = 0;
    for await (const chunk of file.createReadStream({ start: 0, autoClose: false })) {
      size += chunk.length;
      if (cancelled() || size > expected.size) throw new Error();
      if (copy) await copy.writeFile(chunk);
      sha256.update(chunk); sha512.update(chunk);
    }
    if (size !== expected.size || sha256.digest("hex") !== expected.sha256) throw new Error();
    if (copy) await file.close();
    return { file: copy || file, size, sha512: sha512.digest("base64") };
  } catch (error) {
    await Promise.all([file?.close(), copy?.close()]);
    if (cancelled()) throw failure("native_install_unavailable");
    if (error.code === "ENOSPC" || error.code === "EDQUOT") throw failure("native_space_insufficient");
    throw failure("native_package_changed");
  }
}

async function privateFeed(source, release, squirrel = false) {
  const authorization = `Bearer ${randomBytes(32).toString("hex")}`;
  const filename = squirrel ? `${randomBytes(32).toString("hex")}.zip` : `${release.releaseId}-${release.arch}.zip`;
  const info = { version: release.version, files: [{ url: filename, size: source.size, sha512: source.sha512 }],
    path: filename, sha512: source.sha512, releaseDate: new Date().toISOString() };
  let url, served = false;
  const server = http.createServer((request, response) => {
    if (!["GET", "HEAD"].includes(request.method)) { response.writeHead(405); response.end(); return; }
    let pathname;
    try { pathname = new URL(request.url, "http://127.0.0.1").pathname; } catch { response.writeHead(400); response.end(); return; }
    const packageRequest = pathname === `/${filename}`;
    // Squirrel authenticates the feed request. Its separate ZIP request uses
    // the unguessable URL returned exclusively to that authenticated client.
    if (!squirrel || !packageRequest) {
      if (squirrel && pathname !== "/") { response.writeHead(404); response.end(); return; }
      const received = Buffer.from(request.headers.authorization || ""), wanted = Buffer.from(authorization);
      if (received.length !== wanted.length || !timingSafeEqual(received, wanted)) { response.writeHead(401); response.end(); return; }
    }
    if (pathname === (squirrel ? "/" : "/latest-mac.yml")) {
      const metadata = Buffer.from(JSON.stringify(squirrel ? { url: url + filename } : info));
      response.writeHead(200, { "Content-Type": "application/json", "Content-Length": metadata.length });
      response.end(request.method === "HEAD" ? undefined : metadata); return;
    }
    if (!packageRequest) { response.writeHead(404); response.end(); return; }
    response.writeHead(200, { "Content-Type": "application/zip", "Content-Length": source.size });
    if (request.method === "HEAD") { response.end(); return; }
    // Each request reads its own offset. Closing it never closes another
    // request's descriptor or reopens a mutable pathname.
    const stream = Readable.from((async function* () {
      let at = 0;
      while (at < source.size) {
        const buffer = Buffer.allocUnsafe(Math.min(256 * 1024, source.size - at));
        const { bytesRead } = await source.file.read(buffer, 0, buffer.length, at);
        if (!bytesRead) throw failure("native_package_changed");
        at += bytesRead;
        yield buffer.subarray(0, bytesRead);
      }
    })());
    stream.on("error", () => response.destroy());
    response.on("finish", () => { served = true; });
    response.on("close", () => stream.destroy());
    stream.pipe(response);
  });
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(0, "127.0.0.1", resolve); });
  url = `http://127.0.0.1:${server.address().port}/`;
  return { url, packageURL: url + filename, served: () => served, headers: { Authorization: authorization },
    close: () => new Promise(resolve => { server.close(resolve); server.closeAllConnections(); }) };
}

// Electron may emit an asynchronous error after the application cancels a check.
const ignoreLateNativeError = () => {};

function createNativeUpdateInstaller({ platform = process.platform, arch = process.arch, currentVersion, isPackaged,
  resourcesPath, createUpdater, nativeAutoUpdater, spawn = spawnProcess, setQuitting = () => {}, quit,
  handoffTimeoutMs = 10 * 60_000 } = {}) {
  let updater, disposed = false, preparing = false, installing = false, terminal = false, currentStage;
  let closeFeed, cancelHandoff;
  const nativePlatform = platform === "win32" ? "windows" : platform;
  const nativeArch = arch === "x64" ? "amd64" : arch;
  const capability = configuration => {
    try {
      if (disposed || !isPackaged || !["win32", "darwin"].includes(platform)
        || configuration.version !== currentVersion || configuration.platform !== nativePlatform || configuration.arch !== nativeArch
        || ![1, 2].includes(configuration.updaterProtocol) || ![configuration.trustDomain, configuration.audience, configuration.channel, configuration.releaseId].every(id)
        || typeof configuration.signingIdentity !== "string" || !configuration.signingIdentity.trim()) throw new Error();
      if (configuration.mode === "windows-policy") {
        if (platform !== "win32" || arch !== "x64" || configuration.updaterProtocol !== 2
          || configuration.audience !== "official" || !windowsPolicyVersion(configuration.channel, currentVersion)) throw new Error();
        return configuration.updaterProtocol === 2 ? { supported: true, fileDelta: true } : { supported: true };
      }
      if (platform !== "darwin" || configuration.mode !== "official") throw new Error();
      const filename = path.join(resourcesPath, "app-update.yml");
      const stat = fs.lstatSync(filename);
      if (!stat.isFile() || stat.size > 64 * 1024) throw new Error();
      const meta = JSON.parse(fs.readFileSync(filename, "utf8"));
      const expected = { protocol: configuration.updaterProtocol, releaseId: configuration.releaseId, version: currentVersion, mode: "official",
        platform: nativePlatform, arch: nativeArch, signingIdentity: configuration.signingIdentity };
      if (!meta.lazymind || Object.entries(expected).some(([key, value]) => meta.lazymind[key] !== value)
        || meta.updaterCacheDirName !== `LazyMind-${configuration.trustDomain}-${configuration.audience}-${configuration.channel}`) throw new Error();
      return configuration.updaterProtocol === 2 ? { supported: true, fileDelta: true } : { supported: true };
    } catch { return { supported: false, reason: "native_install_unavailable" }; }
  };

  const spaceFor = async (configuration, release, packagePath, delivery = release.package, snapshotDevice) => {
    if (configuration.updaterProtocol !== 2) return;
    const expanded = release.package?.unpackedBytes, size = delivery?.size;
    if (!Number.isSafeInteger(expanded) || expanded <= 0 || !Number.isSafeInteger(size) || size <= 0) throw failure("native_space_unknown");
    const needed = expanded * 2 + size * 2 + 256 * 1024 * 1024;
    if (!Number.isSafeInteger(needed)) throw failure("native_space_unknown");
    for (const directory of [path.dirname(packagePath), path.dirname(resourcesPath)]) {
      let stat, reserved = 0n;
      try {
        stat = await fs.promises.statfs(directory, { bigint: true });
        // The private ZIP already consumes its share on the snapshot volume.
        if (snapshotDevice !== undefined && (await fs.promises.stat(directory, { bigint: true })).dev === snapshotDevice) {
          reserved = BigInt(size);
        }
      } catch { throw failure("native_space_unknown"); }
      if (stat.bavail * stat.bsize < BigInt(needed) - reserved) throw failure("native_space_insufficient");
    }
  };

  const windowsPolicyInstall = transactionId => new Promise((resolve, reject) => {
    let child, spawned = false, settled = false, frame = Buffer.alloc(0);
    const finish = error => {
      if (settled) return;
      settled = true; clearTimeout(timer); cancelHandoff = undefined;
      if (!error || error.handoffStarted) terminal = true;
      child?.stdout?.removeListener("data", read);
      child?.stdout?.destroy();
      child?.unref();
      if (error) { reject(error); return; }
      try { setQuitting(true); quit(); resolve({ handoff: true }); }
      catch { reject(failure("native_handoff_unknown", true)); }
    };
    const unknown = () => finish(failure("native_handoff_unknown", true));
    const read = chunk => {
      const newline = chunk.indexOf(10);
      const next = newline < 0 ? chunk : chunk.subarray(0, newline);
      if (frame.length + next.length > 4096) { unknown(); return; }
      frame = Buffer.concat([frame, next]);
      if (newline < 0) return;
      let message;
      try { message = JSON.parse(frame.toString("utf8")); }
      catch { unknown(); return; }
      if (message?.status === "check_failed" && /^[a-z_]{1,64}$/.test(message.reason || "")) {
        finish(failure(message.reason, true)); return;
      }
      if (message?.status !== "handoff_accepted" || message.transactionId !== transactionId) { unknown(); return; }
      finish();
    };
    const timer = setTimeout(unknown, handoffTimeoutMs);
    cancelHandoff = unknown;
    try {
      const helper = path.join(resourcesPath, "runtime", "bin", "lazymind-update-helper.exe");
      child = spawn(helper, ["windows-handoff", transactionId], { shell: false, detached: true, windowsHide: true, stdio: ["ignore", "pipe", "ignore"] });
      child.once("spawn", () => { spawned = true; });
      child.once("error", () => spawned ? unknown() : finish(failure("native_install_failed")));
      // A clean exit can precede delivery of its final stdout bytes.
      child.once("exit", code => { if (code !== 0) unknown(); });
      child.once("close", unknown);
      child.stdout.once("end", unknown);
      child.stdout.once("error", unknown);
      child.stdout.on("data", read);
    } catch { if (child) unknown(); else finish(failure("native_install_failed")); }
  });

  // electron-updater 6.6.2's quitAndInstall registers an anonymous native
  // downloaded callback. Own that one callback so a cancelled attempt cannot
  // install later; retain its handleUpdateDownloaded implementation unchanged.
  const macInstall = squirrelFeed => new Promise((resolve, reject) => {
    const native = nativeAutoUpdater || require("electron").autoUpdater;
    const events = squirrelFeed ? native : updater;
    let settled = false, dispatched = false;
    const finish = error => {
      if (settled) return;
      settled = true; clearTimeout(timer); cancelHandoff = undefined;
      native.removeListener("update-downloaded", downloaded);
      native.removeListener("before-quit-for-update", accepted);
      events.removeListener("error", failed);
      if (squirrelFeed) native.removeListener("update-not-available", failed);
      if (error) { if (!dispatched) setQuitting(false); reject(error); }
      else resolve({ handoff: true });
    };
    const accepted = () => { if (dispatched) finish(); };
    const failed = () => finish(failure(dispatched ? "native_handoff_unknown" : "native_install_failed", dispatched));
    const downloaded = (_event, _notes, _name, _date, updateURL) => {
      if (settled || disposed || dispatched) return;
      if (squirrelFeed && (updateURL !== squirrelFeed.packageURL || !squirrelFeed.served())) return;
      dispatched = true; terminal = true;
      native.removeListener("update-downloaded", downloaded);
      try {
        setQuitting(true);
        if (squirrelFeed) native.quitAndInstall();
        else if (typeof updater.handleUpdateDownloaded === "function") updater.handleUpdateDownloaded();
        else updater.quitAndInstall(); // External adapter's synchronous handoff boundary.
      } catch { failed(); }
    };
    const timer = setTimeout(failed, handoffTimeoutMs);
    cancelHandoff = failed;
    native.on("before-quit-for-update", accepted);
    events.once("error", failed);
    if (squirrelFeed) {
      if (!native.listeners("error").includes(ignoreLateNativeError)) native.on("error", ignoreLateNativeError);
      native.once("update-not-available", failed);
      native.on("update-downloaded", downloaded);
      try {
        native.setFeedURL({ url: squirrelFeed.url, headers: squirrelFeed.headers });
        native.checkForUpdates();
      } catch { failed(); }
    } else if (typeof updater.handleUpdateDownloaded !== "function" || updater.squirrelDownloadedUpdate) downloaded();
    else {
      native.on("update-downloaded", downloaded);
      try { native.checkForUpdates(); } catch { failed(); }
    }
  });

  return {
    capability,
    async prepare({ configuration, release, receipt, transactionId }) {
      if (!capability(configuration).supported) throw failure("native_install_unavailable");
      if (preparing || installing || terminal) throw failure("native_update_busy");
      if (!release || !id(release.releaseId) || typeof release.version !== "string" || !release.version || release.version.length > 128
        || release.platform !== configuration.platform || release.arch !== configuration.arch || release.signingIdentity !== configuration.signingIdentity
        || receipt?.releaseId !== release.releaseId || receipt.version !== release.version) throw failure("native_identity_mismatch");
      const windowsPolicy = configuration.mode === "windows-policy";
      if (windowsPolicy && (typeof transactionId !== "string" || !/^[a-f0-9]{32}$/.test(transactionId)
        || !windowsPolicyVersion(configuration.channel, release.version) || typeof receipt.packagePath !== "string" || !path.isAbsolute(receipt.packagePath)
        || receipt.packagePath.includes("\0"))) throw failure("native_identity_mismatch");
      const delta = receipt.fileDelta;
      if (windowsPolicy && !delta && !validWindowsFullDelivery(receipt.packagePath, release.package)) throw failure("native_identity_mismatch");
      if (delta && (configuration.updaterProtocol !== 2 || delta.sourceReleaseId !== configuration.releaseId
        || delta.targetPackageSHA256 !== release.package.sha256 || !/^[a-f0-9]{64}$/.test(delta.artifact?.sha256 || "")
        || typeof delta.path !== "string" || !path.isAbsolute(delta.path)
        || path.basename(delta.path) !== delta.artifact.sha256 + ".delta.zip"
        || (windowsPolicy ? receipt.packagePath !== delta.path :
          (typeof receipt.packagePath !== "string" || !path.isAbsolute(receipt.packagePath) ||
           path.dirname(receipt.packagePath) !== path.dirname(delta.path) ||
           path.basename(receipt.packagePath) !== delta.macPackage?.sha256 + ".mac.zip")))) throw failure("native_identity_mismatch");
      const selected = { releaseId: release.releaseId, version: release.version, arch: release.arch };
      const directSquirrel = !windowsPolicy && configuration.updaterProtocol === 2;
      const descriptor = !windowsPolicy && delta ? delta.macPackage : release.package;
      const expected = { size: descriptor?.size, sha256: descriptor?.sha256 };
      if (!Number.isSafeInteger(expected.size) || !/^[a-f0-9]{64}$/.test(expected.sha256 || "")) throw failure("native_identity_mismatch");
      preparing = true;
      let source, feed;
      try {
        await currentStage?.dispose();
        if (!windowsPolicy || !delta) await spaceFor(configuration, release, receipt.packagePath, expected);
        if (!windowsPolicy) source = await verifiedFile(receipt.packagePath, expected, directSquirrel, () => disposed);
        if (disposed) throw failure("native_install_unavailable");
        let filename = receipt.packagePath;
        if (!windowsPolicy && !directSquirrel) {
          if (!updater) {
            updater = createUpdater ? createUpdater() : new (require("electron-updater").MacUpdater)();
            updater.logger = null;
            // The library has its own error listener in production; retain a
            // handler for late native events even after a handoff has failed.
            updater.on("error", () => {});
          }
          updater.autoDownload = false; updater.autoInstallOnAppQuit = false;
          // MacUpdater uses this flag to choose native quitAndInstall over plain app.quit.
          updater.autoRunAppAfterInstall = true;
          updater.channel = "latest"; updater.allowPrerelease = true; updater.allowDowngrade = false;
          updater.disableDifferentialDownload = true;
          await updater.netSession.setProxy({ mode: "direct" });
          feed = await privateFeed(source, selected);
          closeFeed = feed.close;
          updater.requestHeaders = feed.headers;
          updater.setFeedURL({ provider: "generic", url: feed.url });
          const result = await updater.checkForUpdates();
          if (disposed || result?.isUpdateAvailable !== true || result.updateInfo?.version !== selected.version) throw failure("native_identity_mismatch");
          const files = await updater.downloadUpdate();
          if (disposed || !Array.isArray(files) || files.length !== 1 || typeof files[0] !== "string") throw failure("native_prepare_failed");
          const verified = await verifiedFile(files[0], expected);
          await verified.file.close();
          filename = files[0];
        }
        const snapshot = directSquirrel ? source : undefined;
        const snapshotDevice = snapshot ? (await snapshot.file.stat({ bigint: true })).dev : undefined;
        if (disposed) throw failure("native_install_unavailable");
        if (snapshot) source = undefined; // Transfer ownership to the stage.
        let closing;
        const releaseSnapshot = () => closing ??= snapshot?.file.close() ?? Promise.resolve();
        const stage = { attempt: null, async dispose() {
          if (currentStage === stage) {
            currentStage = undefined;
            cancelHandoff?.();
          }
          await stage.attempt?.catch(() => {});
          await releaseSnapshot();
        } };
        currentStage = stage;
        return { dispose: stage.dispose, install() {
          if (stage.attempt) return stage.attempt;
          stage.attempt = (async () => {
            if (disposed || currentStage !== stage || preparing || installing || terminal) throw failure("native_install_unavailable");
            installing = true;
            let squirrelFeed;
            try {
              if (!windowsPolicy || !delta) await spaceFor(configuration, release, filename, expected, snapshotDevice);
              if (disposed || currentStage !== stage) throw failure("native_install_unavailable");
              if (windowsPolicy) return await windowsPolicyInstall(transactionId);
              if (snapshot) squirrelFeed = await privateFeed(snapshot, selected, true);
              else await (await verifiedFile(filename, expected)).file.close();
              if (disposed || currentStage !== stage) throw failure("native_install_unavailable");
              return await macInstall(squirrelFeed);
            } finally {
              await squirrelFeed?.close();
              await releaseSnapshot();
              installing = false;
            }
          })();
          return stage.attempt;
        } };
      } catch (error) {
        if (error?.code?.startsWith("native_")) throw error;
        throw failure(error?.code === "ERR_UPDATER_INVALID_SIGNATURE" ? "native_signature_invalid" : "native_prepare_failed");
      } finally {
        if (feed) await feed.close();
        closeFeed = undefined;
        await source?.file.close();
        preparing = false;
      }
    },
    dispose() {
      disposed = true;
      void currentStage?.dispose();
      void closeFeed?.();
    },
  };
}
module.exports = { createNativeUpdateInstaller };
