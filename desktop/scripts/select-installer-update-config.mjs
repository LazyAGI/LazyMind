// Select the public configuration for the source actually checked out by the installer.
import { pathToFileURL } from "node:url";
import path from "node:path";

export function selectInstallerUpdateConfig(isTag, tagJSON, branchJSON) {
  if (!["true", "false"].includes(isTag)) throw new Error("Expected the checkout's tag result");
  const tag = tagJSON ? JSON.parse(tagJSON) : undefined;
  const branch = branchJSON ? JSON.parse(branchJSON) : undefined;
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
  console.log(JSON.stringify(selectInstallerUpdateConfig(process.env.IS_TAG, process.env.TAG_CONFIG, process.env.BRANCH_CONFIG)));
}
