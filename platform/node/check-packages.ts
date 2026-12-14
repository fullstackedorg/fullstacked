// Every npm package of the runtime ships a README, a LICENSE and complete metadata (Socket and
// npm score packages without them lower). Run before publishing: `node check-packages.ts
// <version>`, or through prepare-package.ts --inject, which checks the fullstacked package and
// the six @fullstacked/<platform> packages (Linux and Windows ones copied in from their hosts).
import fs from "node:fs";
import path from "node:path";
import url from "node:url";

const currentDirectory = path.dirname(url.fileURLToPath(import.meta.url));

export const platforms = [
    "darwin-arm64",
    "darwin-x64",
    "linux-arm64",
    "linux-x64",
    "win32-arm64",
    "win32-x64"
];

const requiredFields = [
    "name",
    "version",
    "description",
    "author",
    "license",
    "homepage",
    "repository",
    "bugs",
    "keywords"
];

function checkPackage(directory: string, version?: string) {
    const problems: string[] = [];
    for (const file of ["package.json", "README.md", "LICENSE"]) {
        if (!fs.existsSync(path.resolve(directory, file))) {
            problems.push(`missing ${file}`);
        }
    }
    const packageJsonPath = path.resolve(directory, "package.json");
    if (fs.existsSync(packageJsonPath)) {
        const packageJson = JSON.parse(
            fs.readFileSync(packageJsonPath, "utf8")
        );
        for (const field of requiredFields) {
            if (!packageJson[field])
                problems.push(`package.json has no ${field}`);
        }
        if (version && packageJson.version !== version) {
            problems.push(
                `version ${packageJson.version}, expected ${version}`
            );
        }
    }
    return problems;
}

export function checkPackages(version?: string) {
    const directories = [
        currentDirectory,
        ...platforms.map((platform) =>
            path.resolve(currentDirectory, "..", "@fullstacked", platform)
        )
    ];
    const failures = directories
        .map((directory) => ({
            directory: path.relative(
                path.resolve(currentDirectory, ".."),
                directory
            ),
            problems: checkPackage(directory, version)
        }))
        .filter(({ problems }) => problems.length);
    if (failures.length) {
        throw new Error(
            "npm packages are incomplete:\n" +
                failures
                    .map(
                        ({ directory, problems }) =>
                            `  ${directory}: ${problems.join(", ")}`
                    )
                    .join("\n")
        );
    }
}

if (import.meta.url === url.pathToFileURL(process.argv[1]).href) {
    checkPackages(process.argv[2]);
    console.log(
        "all 7 npm packages have a README, a LICENSE and complete metadata"
    );
}
