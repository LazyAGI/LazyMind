#!/usr/bin/env node
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { execFileSync } from "node:child_process";
import { isDeepStrictEqual } from "node:util";
import testBuild from "./unsigned-update-build.cjs";

const fields = new Set(["trustDomain", "audience", "channel", "mode", "releaseId", "version", "platform", "arch", "signingIdentity", "updaterProtocol", "policyURL", "allowedOrigins", "publicKeys"]);
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);

export function readUpdateBuildConfig(environment = process.env) {
  const filename = environment.LAZYMIND_DESKTOP_UPDATE_CONFIG;
  const json = environment.LAZYMIND_DESKTOP_UPDATE_CONFIG_JSON;
  if (filename && json) throw new Error("Specify only one public update configuration input");
  try {
    return filename ? JSON.parse(fs.readFileSync(filename, "utf8")) : json ? JSON.parse(json) : undefined;
  } catch { throw new Error("Unable to read public update configuration"); }
}

export function prepareUpdateBuildConfig({ configuration, packageVersion, platform, arch, signingMode, isolatedTestBuild = false }) {
  if (configuration === undefined) return "";
  if (!configuration || Array.isArray(configuration) || typeof configuration !== "object") throw new Error("Invalid public update configuration");
  for (const key of Object.keys(configuration)) if (!fields.has(key)) throw new Error(`Unknown public update configuration field: ${key}`);
  for (const [field, value] of Object.entries({ version: packageVersion, platform, arch })) {
    if (configuration[field] !== undefined && configuration[field] !== value) throw new Error(`Update ${field} mismatch with the actual package`);
  }
  if (!packageVersion || !["darwin/arm64", "darwin/amd64", "windows/amd64"].includes(`${platform}/${arch}`)) throw new Error("Invalid update build target");
  if (isolatedTestBuild) {
    if (platform !== "darwin" || signingMode !== "adhoc") throw new Error("Invalid isolated update test signing mode");
    testBuild.validateUnsignedTestConfig(configuration);
  } else if (configuration.mode === "official") {
    if (platform === "windows") throw new Error("Windows update signing requires windows-policy mode");
    if (configuration.audience !== "official") throw new Error("Official update audience must be official");
    if (signingMode !== "developer-id") throw new Error("Official updates require developer-id signing");
    const prerelease = packageVersion.split("+")[0].split("-")[1];
    if (configuration.channel === "tag") {
      if (configuration.updaterProtocol !== 2 || !require("../electron/src/windows-policy-version.js")("tag", packageVersion)) {
        throw new Error("Package version does not match the official tag channel");
      }
    } else if (!["stable", "beta", "canary"].includes(configuration.channel)
      || (configuration.channel === "stable" && prerelease)
      || (configuration.channel === "beta" && prerelease && !/^(beta|rc)(\.|$)/.test(prerelease))) throw new Error("Package version does not match its update channel");
  } else if (configuration.mode === "windows-policy") {
    const windowsPolicyVersion = require("../electron/src/windows-policy-version.js");
    if (platform !== "windows" || signingMode !== "none" || configuration.audience !== "official"
      || configuration.updaterProtocol !== 2
      || !windowsPolicyVersion(configuration.channel, packageVersion)) {
      throw new Error("Windows policy updates require a supported Windows x64 release and official protocol 2 configuration");
    }
  } else throw new Error("Invalid update mode");
  if (![1, 2].includes(configuration.updaterProtocol)) throw new Error("Unsupported updater protocol");
  if (!configuration.publicKeys || Array.isArray(configuration.publicKeys) || typeof configuration.publicKeys !== "object" || !Object.keys(configuration.publicKeys).length) throw new Error("Update public keys are required");
  for (const value of Object.values(configuration.publicKeys)) {
    if (typeof value !== "string" || !/^[A-Za-z0-9+/]{43}=$/.test(value) || Buffer.from(value, "base64").length !== 32) throw new Error("Only raw Ed25519 public keys may be embedded");
  }
  // The compiled helper's config command performs the authoritative full
  // validation before the build proceeds to packaging or signing.
  return Buffer.from(JSON.stringify({ ...configuration, releaseId: configuration.releaseId ?? `${platform}-${arch}-${packageVersion.replace(/\+/g, "_")}`, version: packageVersion, platform, arch })).toString("base64");
}

export function verifyStagedUpdateConfig(encoded, staged) {
  const expected = encoded ? { status: "enabled", config: JSON.parse(Buffer.from(encoded, "base64").toString("utf8")) }
    : { status: "disabled", reason: "not_configured" };
  if (!isDeepStrictEqual(expected, staged)) throw new Error("Staged update helper configuration mismatch; run a full build before resuming");
}

function main(args) {
  const options = {};
  for (let index = 0; index < args.length; index += 2) {
    if (!["--platform", "--arch", "--signing-mode", "--package", "--verify-helper"].includes(args[index]) || !args[index + 1]) throw new Error("Invalid update build arguments");
    options[args[index]] = args[index + 1];
  }
  let configuration, packageJson;
  try {
    packageJson = JSON.parse(fs.readFileSync(options["--package"], "utf8"));
    configuration = readUpdateBuildConfig();
  } catch { throw new Error("Unable to read package or public update configuration"); }
  const unsigned = testBuild.readUnsignedTestBuildConfig();
  const encoded = prepareUpdateBuildConfig({ configuration: unsigned ?? configuration, packageVersion: packageJson.version,
    platform: options["--platform"], arch: options["--arch"], signingMode: options["--signing-mode"], isolatedTestBuild: Boolean(unsigned) });
  if (options["--verify-helper"]) {
    let staged;
    try {
      staged = JSON.parse(execFileSync(options["--verify-helper"], ["config"], {
        encoding: "utf8", timeout: 35000, maxBuffer: 2 * 1024 * 1024, windowsHide: true, stdio: ["ignore", "pipe", "pipe"],
      }));
    } catch { throw new Error("Unable to validate staged update helper; run a full build before resuming"); }
    verifyStagedUpdateConfig(encoded, staged);
  } else process.stdout.write(`${encoded}\n`);
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) main(process.argv.slice(2));
