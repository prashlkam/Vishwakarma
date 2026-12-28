// Lays out the npm packages under dist/npm, from the programs in dist/.
//
//   node scripts/npm-packages.mjs 1.2.3
//
// "vishwakarma" is a small launcher. The program itself comes from one package
// per platform, of which npm installs only the one that fits: nothing is
// downloaded by an install script. Publish the platform packages first.
import { chmodSync, copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const version = process.argv[2];
if (!/^\d+\.\d+\.\d+(-[\w.]+)?$/.test(version ?? "")) {
  console.error("usage: node scripts/npm-packages.mjs <version>");
  process.exit(1);
}
const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(root, "dist", "npm");
const main = JSON.parse(readFileSync(join(root, "npm", "package.json"), "utf8"));
const { license, repository } = main;

const write = (dir, manifest) => {
  copyFileSync(join(root, "LICENSE"), join(dir, "LICENSE"));
  writeFileSync(join(dir, "package.json"), JSON.stringify(manifest, null, 2) + "\n");
};

main.version = version;
main.optionalDependencies = {};
for (const [os, goos] of [["linux", "linux"], ["darwin", "darwin"], ["win32", "windows"]]) {
  for (const [cpu, goarch] of [["x64", "amd64"], ["arm64", "arm64"]]) {
    const name = `vishwakarma-${os}-${cpu}`;
    const ext = os === "win32" ? ".exe" : "";
    const dir = join(out, name);
    mkdirSync(join(dir, "bin"), { recursive: true });
    const program = join(dir, "bin", `vishwakarma${ext}`);
    copyFileSync(join(root, "dist", `vishwakarma_${goos}_${goarch}${ext}`), program);
    chmodSync(program, 0o755);
    write(dir, { name, version, description: `The vishwakarma program for ${os} ${cpu}`, license, repository, os: [os], cpu: [cpu], files: ["bin"] });
    main.optionalDependencies[name] = version;
  }
}

const dir = join(out, "vishwakarma");
mkdirSync(join(dir, "bin"), { recursive: true });
copyFileSync(join(root, "npm", "launcher.js"), join(dir, "bin", "vishwakarma.js"));
copyFileSync(join(root, "README.md"), join(dir, "README.md"));
write(dir, main);
console.log(`packages for ${version} are in ${out}`);
