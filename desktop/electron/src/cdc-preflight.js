function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

// Keep the native verifier and its file guards alive until the same attempt
// stops the runtime. Closing the pipe before commit cannot authorize a switch.
function startCDCPreflight({ spawn, helper, windows, transactionId, timeout, setQuitting, quit }) {
  const child = spawn(helper, [windows ? "windows-preflight" : "preflight", transactionId],
    { detached: true, shell: false, windowsHide: true, stdio: ["pipe", "pipe", "ignore"] });
  const ready = deferred();
  let reply, prepared = false, finished = false, frame = Buffer.alloc(0);
  const timer = setTimeout(() => fail(), timeout);
  const close = () => {
    finished = true;
    clearTimeout(timer);
    child.stdin?.destroy();
    child.stdout?.destroy();
    child.unref();
  };
  function fail(code) {
    if (finished) return;
    close();
    if (!reply) child.kill();
    const reason = code || (reply ? "native_handoff_unknown" : "native_prepare_failed");
    (reply || ready).reject(Object.assign(new Error(reason), { code: reason, handoffStarted: Boolean(reply) }));
  }
  const check = () => {
    if (!prepared || finished || reply) throw Object.assign(new Error("native_prepare_failed"), { code: "native_prepare_failed" });
  };
  child.once("error", () => fail());
  child.once("close", () => fail());
  child.stdin.once("error", () => fail());
  child.stdout.once("error", () => fail());
  child.stdout.once("end", () => fail());
  child.stdout.on("data", chunk => {
    if (finished) return;
    if (frame.length + chunk.length > 4096) return fail();
    frame = Buffer.concat([frame, chunk]);
    if (!frame.includes(10)) return;
    let value;
    try { value = JSON.parse(frame.toString("utf8")); } catch { return fail(); }
    frame = Buffer.alloc(0);
    if (value?.status === "check_failed" && /^[a-z_]{1,64}$/.test(value.reason || "")) return fail(value.reason);
    if (!prepared && value?.status === "preflight_ready" && value.transactionId === transactionId) {
      prepared = true;
      ready.resolve();
      return;
    }
    if (!reply || !(windows ? value?.status === "handoff_accepted" && value.transactionId === transactionId
      : value?.status === "accepted")) return fail();
    close();
    try { setQuitting(true); quit(); reply.resolve({ handoff: true }); }
    catch { reply.reject(Object.assign(new Error("native_handoff_unknown"), { code: "native_handoff_unknown", handoffStarted: true })); }
  });
  return { ready: ready.promise, check, dispose: () => fail(), install() {
    check();
    reply = deferred();
    try { child.stdin.end("1"); } catch { fail(); }
    return reply.promise;
  } };
}

module.exports = { startCDCPreflight };
