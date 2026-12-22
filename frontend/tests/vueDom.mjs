import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import ts from "typescript";
import { Window } from "happy-dom";

const require = createRequire(import.meta.url);
export const window = new Window({ url: "http://localhost" });
const originals = new Map();
for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLInputElement", "SVGElement", "Event", "MouseEvent", "IntersectionObserver", "getComputedStyle", "requestAnimationFrame", "cancelAnimationFrame", "setTimeout", "clearTimeout", "setInterval", "clearInterval"]) {
  originals.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
  Object.defineProperty(globalThis, name, { value: name === "window" ? window : window[name], writable: true, configurable: true });
}

export const vue = require("vue");
export const vant = require("vant");
const compiler = require("@vue/compiler-sfc");
export const read = name => readFileSync(new URL("../src/" + name, import.meta.url), "utf8");
export const compile = code => ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, esModuleInterop: true } }).outputText;
export const componentCode = name => compile(compiler.compileScript(compiler.parse(read(name)).descriptor, { id: name, inlineTemplate: true }).content);

export async function closeDom() {
  // Cancel delayed Vant layout work before restoring the global browser objects.
  await window.happyDOM.abort();
  for (const [name, descriptor] of originals) {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
    else delete globalThis[name];
  }
}
