// Select the public configuration for the source actually checked out by the installer.
import { pathToFileURL } from "node:url";
import path from "node:path";
import { normalizeReleaseTag } from "./resolve-release-version.mjs";

function configFromTemplate(templateJSON, platform, repo, track, release) {
  const template = JSON.parse(templateJSON);
  const policy = new URL(template.policyURL);
  if (!repo || policy.origin !== "https://modelscope.cn" || !policy.pathname.startsWith(`/datasets/${repo}/resolve/master/`)
    || policy.username || policy.password || policy.search || policy.hash || !template.trustDomain
    || !Array.isArray(template.allowedOrigins) || !template.allowedOrigins.includes(policy.origin)
    || !Object.keys(template.publicKeys || {}).length || template.updaterProtocol !== 2) {
    throw new Error("Invalid public update template");
  }
  const tag = track === "tag";
  if (tag && !release?.releaseTag) throw new Error("Missing matching protected release tag");
  if (tag) normalizeReleaseTag(release.releaseTag);
  const policyURL = new URL(`in-place/${track}/policy.json`, policy).href;
  const identity = { policyURL, publicKeys: template.publicKeys, allowedOrigins: template.allowedOrigins,
    signingIdentity: template.signingIdentity, updaterProtocol: 2, audience: template.audience };
  if (platform === "macos" && template.mode === "unsigned-test" && template.signingIdentity === "adhoc" &&
    template.audience !== "official" && template.channel === "personal-test") {
    const trustDomain = `inplace-${track}-${template.trustDomain}`;
    if (!tag || !release.officialMac) return { ...identity, mode: "unsigned-test", channel: "personal-test", trustDomain };
    if (!/^[A-Z0-9]{10}$/.test(release.teamId || "")) throw new Error("Missing or invalid Apple Team ID");
    // The old stable policy already occupies the parent directory.
    identity.policyURL = new URL("unified/policy.json", policyURL).href;
    return { ...identity, mode: "official", audience: "official", signingIdentity: release.teamId, trustDomain, channel: "tag" };
  }
  if (platform === "windows" && ["official", "windows-policy"].includes(template.mode) && template.audience === "official") {
    return { ...identity, mode: "windows-policy", channel: tag ? "tag" : "stable", trustDomain: `${track}-${template.trustDomain}` };
  }
  throw new Error("Update template does not match the installer platform");
}

export function selectInstallerUpdateConfig(isTag, tagJSON, branchJSON, templateJSON, platform, repo, release) {
  if (!["true", "false"].includes(isTag)) throw new Error("Expected the checkout's tag result");
  let tag = tagJSON ? JSON.parse(tagJSON) : undefined;
  let branch = branchJSON ? JSON.parse(branchJSON) : undefined;
  if (!branch && isTag === "false" && templateJSON) {
    branch = configFromTemplate(templateJSON, platform, repo, "branch");
  }
  if (!tagJSON && isTag === "true" && templateJSON) {
    tag = configFromTemplate(templateJSON, platform, repo, "tag", release);
  }
  const selected = isTag === "true" ? tag : branch;
  if (!selected?.trustDomain || !selected?.policyURL) throw new Error("Missing public update configuration for this checkout");
  const track = isTag === "true" ? "tag" : "branch";
  if (track === "tag" && selected.audience === "official" && selected.updaterProtocol === 2 && selected.channel !== "tag") {
    throw new Error("Official protocol 2 tags require the tag channel");
  }
  if (selected.mode === "unsigned-test" && !new URL(selected.policyURL).pathname.endsWith(`/in-place/${track}/policy.json`)) {
    throw new Error("Ad-hoc installer must use the policy for its selected build track");
  }
  if (tag && branch && (tag.trustDomain === branch.trustDomain || tag.policyURL === branch.policyURL
    || new URL("./", tag.policyURL).href === new URL("./", branch.policyURL).href)) {
    throw new Error("Branch and tag updates require distinct trust domains and release directories");
  }
  return selected;
}

if (process.argv[1] && pathToFileURL(path.resolve(process.argv[1])).href === import.meta.url) {
  const { IS_TAG, TAG_CONFIG, BRANCH_CONFIG, BRANCH_TEMPLATE, PLATFORM, UPDATE_REPO } = process.env;
  const release = process.env.PROTECTED_TAG === "true" ? {
    releaseTag: process.env.RELEASE_TAG, officialMac: process.env.OFFICIAL_MAC === "true", teamId: process.env.TEAM_ID,
  } : undefined;
  console.log(JSON.stringify(selectInstallerUpdateConfig(IS_TAG, TAG_CONFIG, BRANCH_CONFIG, BRANCH_TEMPLATE, PLATFORM, UPDATE_REPO, release)));
}
