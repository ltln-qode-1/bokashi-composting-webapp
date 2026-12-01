// Compiles and vets the Go API so a compile error fails `turbo run test`.
// Skips loudly (never silently) when no Go toolchain is installed.
import { spawnSync } from "node:child_process";

const probe = spawnSync("go", ["version"], { stdio: "ignore" });
if (probe.error && probe.error.code === "ENOENT") {
  console.warn("=".repeat(72));
  console.warn("WARNING: `go` was not found on PATH; SKIPPING go build and go vet.");
  console.warn("The Go API was NOT compiled by this run. Install Go to enforce it.");
  console.warn("=".repeat(72));
  process.exit(0);
}

for (const args of [["build", "./..."], ["vet", "./..."]]) {
  process.stdout.write(`> go ${args.join(" ")}\n`);
  const res = spawnSync("go", args, { stdio: "inherit" });
  if (res.status !== 0) process.exit(res.status ?? 1);
}
