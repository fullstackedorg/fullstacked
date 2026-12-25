import type { Progress } from "../@types/packages.ts";
import type { Output } from "../fullstacked/command.ts";

const BAR_WIDTH = 20;
// a bar, its percentage and the spaces around them
const BESIDE_NAME = BAR_WIDTH + 10;

/** The packages being installed, a bar each, drawn over the previous ones */
export class ProgressBars {
    private installing = new Map<string, number>();
    private lines = 0;
    private output: Output;

    constructor(output: Output) {
        this.output = output;
    }

    update(progress: Progress) {
        const { name, progress: done } = progress;
        if (!name || done === undefined) return;
        if (done >= 1) this.installing.delete(name);
        else this.installing.set(name, done);
    }

    draw() {
        const width = Math.max(10, this.output.columns - BESIDE_NAME);
        const names = [...this.installing.keys()];
        const longest = Math.min(
            width,
            Math.max(0, ...names.map((name) => name.length))
        );
        const bars = names.map((name) => {
            const done = this.installing.get(name);
            const shown =
                name.length > width ? `${name.slice(0, width - 3)}...` : name;
            const filled = "#".repeat(Math.round(done * BAR_WIDTH));
            return `${shown.padEnd(longest)} [${filled.padEnd(BAR_WIDTH, ".")}] ${Math.round(done * 100)}%\n`;
        });
        this.clear();
        this.output.progress(bars.length ? bars.join("") : "Resolving...\n");
        this.lines = bars.length || 1;
    }

    clear() {
        if (this.lines === 0) return;
        this.output.progress(`\r\x1b[${this.lines}A\x1b[J`);
        this.lines = 0;
    }
}
