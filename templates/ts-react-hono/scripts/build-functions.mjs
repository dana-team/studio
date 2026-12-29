// Bundles each function declared in rcs-app.yaml, functions/<name>/index.ts,
// into one CommonJS file, functions/<name>/dist/index.js, that RCS functions
// (Fission) run as-is. Commit the bundles: Fission never builds TypeScript.
import { existsSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { loadManifest } from "@dana-team/sdk/manifest";
import { build } from "esbuild";

/** cfunc stores function code in a literal of at most 256 KiB. */
export const MAX_BUNDLE_BYTES = 262144;

export async function buildFunctions(root = process.cwd()) {
  const manifest = loadManifest(join(root, "rcs-app.yaml"));
  const built = [];
  for (const fn of manifest.spec.functions ?? []) {
    const entry = join(root, "functions", fn.name, "index.ts");
    if (!existsSync(entry)) throw new Error(`function ${fn.name}: ${entry} does not exist`);
    const outfile = join(root, "functions", fn.name, "dist", "index.js");
    await build({
      entryPoints: [entry],
      outfile,
      bundle: true,
      platform: "node",
      format: "cjs",
      target: "node20",
      minify: true,
      legalComments: "none",
      logLevel: "warning",
      // Functions have no rcs-app.yaml at runtime; @dana-team/sdk reads this instead.
      define: { "process.env.RCS_MANIFEST_JSON": JSON.stringify(JSON.stringify(manifest)) },
      // Fission's Node runtime calls module.exports; the source has a default export.
      footer: { js: "module.exports=module.exports.default||module.exports;" },
    });
    // This package is "type": "module"; mark the CommonJS bundle as such.
    // The whole dist folder is deployed, so index.js must stay its only script.
    writeFileSync(join(root, "functions", fn.name, "dist", "package.json"), '{ "type": "commonjs" }\n');
    const size = statSync(outfile).size;
    if (size > MAX_BUNDLE_BYTES) {
      throw new Error(`function ${fn.name}: bundle is ${size} bytes, over the ${MAX_BUNDLE_BYTES}-byte cfunc limit`);
    }
    built.push({ name: fn.name, size });
  }
  return built;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  for (const { name, size } of await buildFunctions()) console.log(`functions/${name}/dist/index.js  ${size} bytes`);
}
