import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const tsLines = readFileSync(join(root, "ts/openapi.ts"), "utf8").split("\n");
const yamlLines = readFileSync(join(root, "openapi.yaml"), "utf8").split("\n");

// Names declared directly under a block: lines at `indent` between the opener and the first line that dedents.
function declaredNames(lines, opener, indent, keyPattern) {
  const start = lines.findIndex((line) => line === opener);
  if (start === -1) return null;
  const names = [];
  for (let i = start + 1; i < lines.length; i++) {
    const line = lines[i];
    if (line.trim() === "") continue;
    const lead = line.length - line.trimStart().length;
    if (lead < indent) break;
    if (lead === indent) {
      const match = line.match(keyPattern);
      if (match) names.push(match[1]);
    }
  }
  return names;
}

const tsNames = declaredNames(tsLines, "    schemas: {", 8, /^\s*([A-Za-z0-9_]+)\??: /);
const yamlNames = declaredNames(yamlLines, "  schemas:", 4, /^\s*([A-Za-z0-9_]+):/);

const problems = [];
if (!tsNames) problems.push("ts/openapi.ts: components.schemas block not found");
if (!yamlNames) problems.push("openapi.yaml: components.schemas block not found");

if (tsNames && yamlNames) {
  const tsSet = new Set(tsNames);
  const yamlSet = new Set(yamlNames);

  for (const name of new Set(tsNames.filter((n, i) => tsNames.indexOf(n) !== i))) {
    problems.push(`ts/openapi.ts: schema "${name}" is declared more than once`);
  }
  for (const name of yamlSet) {
    if (!tsSet.has(name)) problems.push(`schema "${name}" is in openapi.yaml but missing from ts/openapi.ts`);
  }
  for (const name of tsSet) {
    if (!yamlSet.has(name)) problems.push(`schema "${name}" is in ts/openapi.ts but missing from openapi.yaml`);
  }

  const refs = new Set();
  for (const match of tsLines.join("\n").matchAll(/components\["schemas"\]\["([^"]+)"\]/g)) {
    refs.add(match[1]);
  }
  for (const name of refs) {
    if (!tsSet.has(name)) {
      problems.push(`ts/openapi.ts references components["schemas"]["${name}"] which is not declared`);
    }
  }
}

if (problems.length > 0) {
  console.error("openapi contract check failed:");
  for (const problem of problems) console.error(`  - ${problem}`);
  process.exit(1);
}
