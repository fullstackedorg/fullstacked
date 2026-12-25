import { bundleFile } from "fullstacked/bundle";

// what this project gets when it bundles its own files as it runs
const results = [];
for (const file of ["inside.ts", "outside.ts"]) {
    const { Errors } = await bundleFile(file, { inMemory: true });
    results.push(`${file}: ${Errors?.at(0)?.Text ?? "bundled"}`);
}
const pre = document.createElement("pre");
pre.textContent = results.join("\n");
document.body.append(pre);
