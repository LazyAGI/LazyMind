#!/usr/bin/env node

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export function normalizeReleaseTag(tag) {
  const trimmed = String(tag || "").trim();
  const match = trimmed.match(
    /^v?(\d+)\.(\d+)\.(\d+)(?:(a|b|rc)(\d+)|-(alpha|beta|rc)\.(\d+))?$/i,
  );
  if (!match) {
    throw new Error(
      `Unsupported release tag ${JSON.stringify(trimmed)}; expected vMAJOR.MINOR.PATCH, vMAJOR.MINOR.PATCHaN, bN, rcN, or a standard alpha/beta/rc suffix`,
    );
  }

  const base = `${match[1]}.${match[2]}.${match[3]}`;
  const compactChannel = match[4]?.toLowerCase();
  const channel = match[6]?.toLowerCase()
    || ({ a: "alpha", b: "beta", rc: "rc" })[compactChannel];
  const sequence = match[5] || match[7];
  const packageVersion = channel ? `${base}-${channel}.${sequence}` : base;
  return {
    releaseTag: `v${trimmed.replace(/^v/i, "")}`,
    packageVersion,
    artifactVersion: packageVersion,
  };
}

function branchVersion(packageVersion, runNumber) {
  const base = typeof packageVersion === "string" && packageVersion.split(/[-+]/, 1)[0];
  const line = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)$/.exec(base);
  // Windows installers store each numeric version component in 16 bits.
  if (!line || Number(line[1]) > 65535 || Number(line[2]) > 65535) {
    throw new Error("package.json must provide a numeric release line that fits the installer version");
  }
  if (!/^[1-9][0-9]{0,4}$/.test(runNumber) || Number(runNumber) > 65535) {
    throw new Error("The workflow run number must fit in the installer's 16-bit patch component (1–65535)");
  }
  const version = `${line[1]}.${line[2]}.${runNumber}`;
  return { releaseTag: "", packageVersion: version, artifactVersion: version };
}

function parseArguments(argv) {
  const result = {};
  for (let index = 0; index < argv.length; index += 1) {
    const name = argv[index];
    if (!["--tag", "--run-number", "--package", "--github-output"].includes(name)) {
      throw new Error(`Unknown argument ${name}`);
    }
    index += 1;
    if (index >= argv.length || !argv[index]) {
      throw new Error(`${name} requires a value`);
    }
    result[name.slice(2)] = argv[index];
  }
  if (!result.package || Boolean(result.tag) === Boolean(result["run-number"])) {
    throw new Error("Usage: resolve-release-version.mjs (--tag <tag> | --run-number <number>) --package <package.json> [--github-output <path>]");
  }
  return result;
}

function main(argv) {
  const options = parseArguments(argv);
  const packagePath = path.resolve(options.package);
  const packageJson = JSON.parse(fs.readFileSync(packagePath, "utf8"));
  const metadata = options.tag ? normalizeReleaseTag(options.tag) : branchVersion(packageJson.version, options["run-number"]);
  packageJson.version = metadata.packageVersion;
  fs.writeFileSync(packagePath, `${JSON.stringify(packageJson, null, 2)}\n`);

  const output = [
    `release_tag=${metadata.releaseTag}`,
    `package_version=${metadata.packageVersion}`,
    `artifact_version=${metadata.artifactVersion}`,
    `release_channel=${metadata.packageVersion.split("-")[1]?.split(".")[0] || "stable"}`,
    `is_prerelease=${metadata.packageVersion.includes("-")}`,
  ].join("\n");
  if (options["github-output"]) {
    fs.appendFileSync(options["github-output"], `${output}\n`);
  }
  process.stdout.write(`${output}\n`);
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) {
  main(process.argv.slice(2));
}
