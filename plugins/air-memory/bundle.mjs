// Only needed at release time. The standalone binary has no Node dependency.
import { cpSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

process.chdir(fileURLToPath(new URL(".", import.meta.url)));
const go = (args) =>
  execFileSync("go", args, {
    env: { ...process.env, CGO_ENABLED: "0" },
    encoding: "utf8",
  });
const [os, arch] = go(["env", "GOOS", "GOARCH"]).trim().split(/\s+/);
const outDir = resolve("dist", os + "-" + arch);
rmSync(outDir, { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });
const pkg = "node_modules/@fontsource-variable/noto-sans-sc";
rmSync("web/fonts", { recursive: true, force: true });
mkdirSync("web/fonts", { recursive: true });
for (const name of ["index.css", "LICENSE", "files"])
  cpSync(join(pkg, name), join("web/fonts", name), { recursive: true });
const exe = os === "windows" ? "air-memory.exe" : "air-memory";
const binary = join(outDir, exe);
go(["build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", binary, "."]);
const size = statSync(binary).size;
const limit = 25 * 1024 * 1024;
if (size >= limit) throw new Error(`air-memory is ${size} bytes; expected under 25 MiB (${limit})`);
const digest = createHash("sha256").update(readFileSync(binary)).digest("hex");
writeFileSync(join(outDir, "SHA256SUMS"), `${digest}  ${exe}\n`);
console.log(outDir, exe, size);
