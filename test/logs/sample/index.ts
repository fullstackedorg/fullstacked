import { fail } from "./src/fail.ts";
import process from "node:process";

console.log("hello %s", "world", { list: [1, 2], nested: { ok: true } });
console.warn("token is " + process.env.API_TOKEN);
console.error(new Error("handed to the console"));

const circular: { self?: unknown } = {};
circular.self = circular;
console.info(circular, new Map([["key", 1]]), document.createElement("main"));

// a request that fails, and one refused
const port = new URLSearchParams(location.search).get("port");
if (port) {
    await fetch(`http://localhost:${port}/missing?secret=1`).catch(() => {});
    await fetch("http://localhost:1/refused").catch(() => {});
}

const image = document.createElement("img");
image.src = "/no-such-picture.png";
document.body.append(image);

setTimeout(fail);
Promise.reject(new TypeError("nobody caught it"));

const done = document.createElement("p");
done.id = "done";
document.body.append(done);
