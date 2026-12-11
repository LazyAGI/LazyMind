// Select the public configuration for the source actually checked out by the installer.
import { pathToFileURL } from "node:url";
import path from "node:path";

function branchConfigFromTemplate(templateJSON, platform, repo) {
  const template = JSON.parse(templateJSON);
  const policy = new URL(template.policyURL);
  if (!repo || policy.origin !== "https://modelscope.cn" || !policy.pathname.startsWith(`/datasets/${repo}/resolve/master/`)
    || policy.username || policy.password || policy.search || policy.hash || !template.trustDomain
    || !Array.isArray(template.allowedOrigins) || !template.allowedOrigins.includes(policy.origin)
    || !Object.keys(template.publicKeys || {}).length || template.updaterProtocol !== 2) {
    throw new Error("Invalid public branch update template");
  }
  const policyURL = new URL("in-place/branch/policy.json", policy).href;
  const identity = { policyURL, publicKeys: template.publicKeys, allowedOrigins: template.allowedOrigins,
    signingIdentity: template.signingIdentity, updaterProtocol: 2, audience: template.audience };
  if (platform === "macos" && template.mode === "unsigned-test" && template.signingIdentity === "adhoc" &&
    template.audience !== "official" && template.channel === "personal-test") {
    return { ...identity, mode: "unsigned-test", channel: "personal-test", trustDomain: `inplace-branch-${template.trustDomain}` };
  }
  if (platform === "windows" && ["official", "windows-policy"].includes(template.mode) && template.audience === "official") {
    return { ...identity, mode: "windows-policy", channel: "stable", trustDomain: `branch-${template.trustDomain}` };
  }
  throw new Error("Update template does not match the branch installer platform");
}

export function selectInstallerUpdateConfig(isTag, tagJSON, branchJSON, templateJSON, platform, repo) {
  if (!["true", "false"].includes(isTag)) throw new Error("Expected the checkout's tag result");
  const tag = tagJSON ? JSON.parse(tagJSON) : undefined;
  let branch = branchJSON ? JSON.parse(branchJSON) : undefined;
  if (!branch && isTag === "false" && templateJSON) {
    branch = branchConfigFromTemplate(templateJSON, platform, repo);
  }
  const selected = isTag === "true" ? tag : branch;
  if (!selected?.trustDomain || !selected?.policyURL) throw new Error("Missing public update configuration for this checkout");
  const track = isTag === "true" ? "tag" : "branch";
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
  console.log(JSON.stringify(selectInstallerUpdateConfig(IS_TAG, TAG_CONFIG, BRANCH_CONFIG, BRANCH_TEMPLATE, PLATFORM, UPDATE_REPO)));
}
