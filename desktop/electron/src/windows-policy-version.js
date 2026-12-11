const windowsVersion = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(alpha|beta|rc)\.(0|[1-9][0-9]*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/;

module.exports = function windowsPolicyVersion(channel, version) {
  const match = typeof version === "string" && windowsVersion.exec(version);
  return Boolean(match && (channel === "tag" || (channel === "stable" && !match[4])));
};
