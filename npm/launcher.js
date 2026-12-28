#!/usr/bin/env node
// Runs the program from the package for this platform.
"use strict";

const { spawn } = require("node:child_process");

const name = `vishwakarma-${process.platform}-${process.arch}`;
let program;
try {
  program = require.resolve(`${name}/bin/vishwakarma${process.platform === "win32" ? ".exe" : ""}`);
} catch {
  console.error(
    `vishwakarma: the package ${name} is not installed.\n` +
      "Either this platform is not supported, or optional dependencies were left out of the install (--omit=optional).",
  );
  process.exit(1);
}

const child = spawn(program, process.argv.slice(2), { stdio: "inherit" });
// Ctrl+C reaches the program directly; stay until it has shut down.
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(signal, () => signal !== "SIGINT" && child.kill(signal));
child.on("error", (e) => {
  console.error(`vishwakarma: ${e.message}`);
  process.exit(1);
});
child.on("exit", (code, signal) => process.exit(signal ? 1 : (code ?? 1)));
