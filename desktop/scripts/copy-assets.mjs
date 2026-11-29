import { copyFile, mkdir, rename, cp, readFile, access } from "node:fs/promises";
import { join } from "node:path";

// The setup page comes from its own scheme (src/setup-page.ts), which serves only these files from here.
const setup = join("dist", "setup");
await mkdir(setup, { recursive: true });
await copyFile(join("src", "setup.html"), join(setup, "setup.html"));
await copyFile(join("src", "setup.css"), join(setup, "setup.css"));
await copyFile(join("src", "setup.js"), join(setup, "setup.cjs"));
await copyFile(join("src", "assets", "app-icon.png"), join(setup, "app-icon.png"));
await copyFile(join("src", "assets", "app-icon-dark.png"), join(setup, "app-icon-dark.png"));
// The island's page comes from its own scheme (src/island-page.ts), which serves only these three files from here.
const island = join("dist", "island");
await mkdir(island, { recursive: true });
await copyFile(join("src", "island.html"), join(island, "island.html"));
await copyFile(join("src", "island.css"), join(island, "island.css"));
await copyFile(join("src", "island.js"), join(island, "island.cjs"));
await cp(join("src", "locales"), join("dist", "locales"), { recursive: true });
await cp(join("src", "assets"), join("dist", "assets"), { recursive: true });
for (const name of ["preload", "setup-preload", "island-preload", "contract", "link-contract", "notification-permission"]) {
  await rename(join("dist-preload", "desktop", "src", `${name}.cjs`), join("dist", `${name}.cjs`));
}

// The native helper is optional on build hosts without Apple's toolchain.
if (process.platform === "darwin") {
  const { spawnSync } = await import("node:child_process");
  if (spawnSync("xcrun", ["--find", "swiftc"], { stdio: "ignore" }).status === 0) {
    await mkdir(join("dist", "native"), { recursive: true });
    // Universal desktop packages need a helper that runs on both Intel and Apple silicon Macs.
    const { createHash } = await import("node:crypto");
    const source = await readFile("native/macos-dictation.swift");
    const plist = await readFile("native/macos-dictation-info.plist");
    const compiler = spawnSync("xcrun", ["swiftc", "--version"], { encoding: "utf8" }).stdout;
    const sdk = spawnSync("xcrun", ["--show-sdk-version"], { encoding: "utf8" }).stdout;
    const key = createHash("sha256").update(source).update(plist).update(compiler).update(sdk).digest("hex");
    const cache = join("node_modules", ".cache", "persona-dictation", key);
    let cached = true;
    try { await access(cache); } catch { cached = false; }
    if (!cached) {
      const slices = ["arm64", "x86_64"];
      for (const arch of slices) {
        const result = spawnSync("xcrun", ["swiftc", "-O", "-target", `${arch}-apple-macos15.0`, "native/macos-dictation.swift", "-o", `dist/native/macos-dictation-${arch}`, "-framework", "Foundation", "-framework", "AVFoundation", "-framework", "Speech", "-Xlinker", "-sectcreate", "-Xlinker", "__TEXT", "-Xlinker", "__info_plist", "-Xlinker", "native/macos-dictation-info.plist"], { stdio: "inherit" });
        if (result.status !== 0) throw new Error(`Could not compile the ${arch} dictation helper`);
      }
      const combined = spawnSync("xcrun", ["lipo", "-create", ...slices.map(arch => `dist/native/macos-dictation-${arch}`), "-output", "dist/native/macos-dictation"], { stdio: "inherit" });
      if (combined.status !== 0) throw new Error("Could not combine the dictation helper architectures");
      const { unlink } = await import("node:fs/promises");
      await Promise.all(slices.map(arch => unlink(`dist/native/macos-dictation-${arch}`)));
      await mkdir(join("node_modules", ".cache", "persona-dictation"), { recursive: true });
      await copyFile("dist/native/macos-dictation", cache);
    } else {
      await copyFile(cache, "dist/native/macos-dictation");
    }
  }
}
