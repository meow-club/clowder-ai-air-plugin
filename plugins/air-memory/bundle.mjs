// Only needed at release time. The installed plugin has no Node dependency.
import { cpSync, copyFileSync, mkdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

process.chdir(fileURLToPath(new URL(".", import.meta.url)));
const go = (args) =>
  execFileSync("go", args, { env: { ...process.env, CGO_ENABLED: "0" }, encoding: "utf8" });
const [os, arch] = go(["env", "GOOS", "GOARCH"]).trim().split(/\s+/);
const out = resolve("dist", os + "-" + arch, "bundled-plugins", "air-memory");
mkdirSync(out, { recursive: true });
const pkg = "node_modules/@fontsource-variable/noto-sans-sc";
mkdirSync("web/fonts", { recursive: true });
for (const name of ["index.css", "LICENSE", "files"])
  cpSync(join(pkg, name), join("web/fonts", name), { recursive: true });
const exe = os === "windows" ? "air-memory.exe" : "air-memory";
go(["build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", join(out, exe), "."]);
const assets = ["clowder-plugin.json", "memory.html", "settings.html"];
for (const name of assets) copyFileSync(name, join(out, name));
const sums = [...assets, exe].map(
  (name) =>
    createHash("sha256")
      .update(readFileSync(join(out, name)))
      .digest("hex") +
    "  " +
    name,
);
writeFileSync(join(out, "SHA256SUMS"), sums.join("\n") + "\n");
console.log(out, statSync(join(out, exe)).size);
