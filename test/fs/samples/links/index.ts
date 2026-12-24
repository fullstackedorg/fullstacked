import fs from "fs";

// what this project gets through links: there leads outside of it, inside to
// one of its own folders (test/fs/links.ts makes them)
const results: Record<string, string> = {};
async function attempt(name: string, action: () => Promise<unknown>) {
    try {
        results[name] = String(await action());
    } catch (e) {
        results[name] = "error: " + (e.message ?? e);
    }
}
const write = (file: string) =>
    new Promise<void>((resolve, reject) => {
        const stream = fs.createWriteStream(file);
        stream.on("error", reject);
        stream.on("close", resolve);
        stream.end("written");
    });

await attempt("inside", () => fs.promises.readFile("inside/file", "utf8"));
await attempt("inside page", async () => (await fetch("/inside/file")).text());
await attempt("inside write", () => write("inside/new"));
await attempt("exists", async () => fs.existsSync("there/secret"));
await attempt("read", () => fs.promises.readFile("there/secret", "utf8"));
await attempt("page", async () => (await fetch("/there/secret")).status);
await attempt("real path", () => fs.promises.realpath("inside/file"));
await attempt("real path outside", () => fs.promises.realpath("there/secret"));
await attempt("write", () => fs.promises.writeFile("there/secret", "written"));
await attempt("write stream", () => write("there/new"));
await attempt("remove the link", () => fs.promises.unlink("there"));

const pre = document.createElement("pre");
pre.textContent = JSON.stringify(results);
document.body.append(pre);
