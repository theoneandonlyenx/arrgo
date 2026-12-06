import { readdir, rm } from "fs/promises";
import { watch } from "fs";
import { dirname, join, relative, resolve } from "path";

const isWatch = process.argv.includes("--watch");
const outDir = "../internal/web/static/dist";

function fail(message: string): never {
    console.error(`[build] ${message}`);
    process.exit(1);
}

// The server maps /sw.js to the static root so the worker controls the whole app.
async function copyPublic(): Promise<void> {
    for (const entry of await readdir("./public")) {
        await Bun.write(join(outDir, "..", entry), Bun.file(join("./public", entry)));
    }
    await Bun.write(join(outDir, "..", "THIRD_PARTY_NOTICES.md"), Bun.file("../THIRD_PARTY_NOTICES.md"));
}

async function writeShell(source: string, dest: string, entryPath: string): Promise<void> {
    const content = await Bun.file(source).text();
    if (!content.includes("<!-- ARRGO_ENTRY -->")) {
        throw new Error(`frontend/${source} is missing the <!-- ARRGO_ENTRY --> placeholder`);
    }
    const entryTag = `<script type="module" src="/static/dist/${entryPath}"></script>`;
    await Bun.write(dest, content.replace("<!-- ARRGO_ENTRY -->", entryTag));
}

async function prune(dir: string, keep: Set<string>): Promise<void> {
    for (const entry of await readdir(dir, { withFileTypes: true })) {
        const path = join(dir, entry.name);
        const rel = relative(outDir, path);
        if (!keep.has(rel)) {
            await rm(path, { recursive: true, force: true });
        } else if (entry.isDirectory()) {
            await prune(path, keep);
        }
    }
}

async function buildOnce(): Promise<boolean> {
    const result = await Bun.build({
        entrypoints: ["./src/index.ts"],
        outdir: outDir,
        minify: !isWatch,
        sourcemap: isWatch ? "inline" : "none",
        splitting: true,
        // Fonts imported from TS resolve to absolute URLs under the static mount.
        publicPath: "/static/dist/",
        naming: {
            entry: "[dir]/[name]-[hash].js",
            chunk: "chunk-[hash].js",
            asset: "asset-[hash].[ext]",
        },
        define: {
            "process.env.NODE_ENV": JSON.stringify(isWatch ? "development" : "production"),
        },
    });

    if (!result.success) {
        console.error("Build failed");
        for (const message of result.logs) {
            console.error(message);
        }
        return false;
    }

    const outputs = result.outputs.map((o) => ({ kind: o.kind, rel: relative(resolve(outDir), resolve(o.path)) }));
    const entries = outputs.filter((o) => o.kind === "entry-point").map((o) => o.rel);
    const dashboardEntry = entries[0];
    if (!dashboardEntry) {
        console.error("Build did not produce an entry-point output");
        return false;
    }

    // Prune only after a successful build, so a failed one leaves the last working page in place.
    const keep = new Set<string>();
    for (const o of outputs) {
        for (let rel = o.rel; rel !== "." && rel !== ""; rel = dirname(rel)) {
            keep.add(rel);
        }
    }
    await prune(outDir, keep);

    await copyPublic();
    await writeShell("index.html", "../internal/web/static/index.html", dashboardEntry);
    return true;
}

if (isWatch) {
    const ok = await buildOnce();
    if (!ok) fail("initial watch build failed");
    console.log("Watching for changes...");
    // Serialize rebuilds so a prune can't run between another rebuild's output and its index.html update.
    let queue: Promise<void> = Promise.resolve();
    const watcher = watch("./src", { recursive: true }, () => {
        queue = queue.then(async () => {
            try {
                await buildOnce();
            } catch (e) {
                console.error("Rebuild error:", e);
            }
        });
    });
    process.on("SIGINT", () => {
        watcher.close();
        process.exit(0);
    });
} else {
    try {
        const ok = await buildOnce();
        if (!ok) fail("build failed");
        console.log(`[${new Date().toISOString()}] Build successful!`);
    } catch (e) {
        fail(`build error: ${e}`);
    }
}
