// Links a project has, a cloned repository's for instance: they are followed
// inside the project only. The project runs in a page: the tests' own context
// is the CLI's, which goes where the user can.
import test, { after, before, suite } from "node:test";
import assert from "node:assert";
import nodeFs from "node:fs";
import os from "node:os";
import path from "node:path";
import { createBrowser } from "../browser.ts";
import bundle from "../../core/internal/bundle/lib/bundle/index.ts";
import * as fs from "../../core/internal/bundle/lib/fs/index.ts";

const sample = "test/fs/samples/links";
// what the test adds to the sample
const added = ["there", "inside", "own", "out"];

suite("fs - links", () => {
    let outside: string;

    const clean = () => {
        for (const name of added) {
            nodeFs.rmSync(path.join(sample, name), {
                recursive: true,
                force: true
            });
        }
    };

    before(() => {
        clean();
        outside = nodeFs.mkdtempSync(path.join(os.tmpdir(), "outside-"));
        nodeFs.writeFileSync(path.join(outside, "secret"), "secret");
        nodeFs.mkdirSync(path.join(sample, "own"));
        nodeFs.writeFileSync(path.join(sample, "own/file"), "own");
        // a junction on Windows: no right is needed
        const link = (target: string, name: string) =>
            nodeFs.symlinkSync(target, path.join(sample, name), "junction");
        link(outside, "there");
        link(path.resolve(sample, "own"), "inside");
    });

    after(() => {
        clean();
        nodeFs.rmSync(outside, { recursive: true, force: true });
    });

    test("a project follows no link outside of its folder", async () => {
        // the CLI's context does
        assert.equal(
            await fs.promises.readFile(sample + "/there/secret", "utf8"),
            "secret"
        );

        const { Errors } = await bundle.bundle(sample + "/index.ts");
        assert.deepEqual(Errors ?? [], []);
        const browser = await createBrowser(sample);
        try {
            const page = await browser.createPage();
            const results = JSON.parse(await page.getTextContent("pre"));

            assert.equal(results["inside"], "own");
            assert.equal(results["inside page"], "own");
            assert.equal(results["inside write"], "undefined");
            assert.equal(results["exists"], "false");
            assert.equal(results["page"], "404");
            assert.equal(results["real path"], path.normalize("/own/file"));
            for (const name of [
                "read",
                "real path outside",
                "write",
                "write stream"
            ]) {
                assert.match(results[name], /outside of the project/, name);
            }
            assert.equal(results["remove the link"], "undefined");
            await page.page.close();
        } finally {
            await browser.end();
        }

        assert.equal(nodeFs.existsSync(path.join(sample, "there")), false);
        assert.deepEqual(nodeFs.readdirSync(outside), ["secret"]);
        assert.equal(
            nodeFs.readFileSync(path.join(outside, "secret"), "utf8"),
            "secret"
        );
    });
});
