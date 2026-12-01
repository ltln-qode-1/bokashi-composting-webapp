import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// Checks fixtures/analytics-responses.json against the analytics response
// schemas in openapi.yaml. The schemas are read as text, like check-openapi.mjs.
const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const yamlLines = readFileSync(join(root, "openapi.yaml"), "utf8").split("\n");
const fixture = JSON.parse(readFileSync(join(root, "fixtures/analytics-responses.json"), "utf8"));

const SEGMENTS = ["new", "activated", "engaged", "power", "at_risk", "dormant", "churned"];
const DAY_BASES = ["account_tz", "utc_fallback"];
const USER_KEY = /user[_-]?(id|hash)|^uid$/i;

function lead(line) {
  return line.length - line.trimStart().length;
}

// Lines of the block opened at `start`: everything indented deeper than it.
function blockOf(lines, start) {
  const out = [];
  for (let i = start + 1; i < lines.length; i++) {
    if (lines[i].trim() !== "" && lead(lines[i]) <= lead(lines[start])) break;
    out.push(lines[i]);
  }
  return out;
}

function typeOf(text) {
  const match = text.match(/\btype: (\[[^\]]*\]|[a-z]+)/);
  if (!match) return null;
  return match[1].replace(/[[\]" ]/g, "").split(",");
}

function parseSchema(name) {
  const schemasAt = yamlLines.findIndex((l) => l === "  schemas:");
  const schemas = blockOf(yamlLines, schemasAt);
  const at = schemas.findIndex((l) => l === `    ${name}:`);
  if (at === -1) return null;
  const body = blockOf(schemas, at);
  const requiredLine = body.find((l) => /^\s+required: \[/.test(l));
  const required = requiredLine ? requiredLine.match(/\[(.*)\]/)[1].split(",").map((s) => s.trim()) : [];
  const propsAt = body.findIndex((l) => l.trim() === "properties:");
  const props = {};
  if (propsAt !== -1) {
    const propLines = blockOf(body, propsAt);
    const indent = propLines.length ? lead(propLines[0]) : 0;
    propLines.forEach((line, i) => {
      if (line.trim() === "" || lead(line) !== indent) return;
      const key = line.match(/^\s*([A-Za-z0-9_]+):/)[1];
      const text = [line, ...blockOf(propLines, i)].join(" ");
      const ref = text.match(/\$ref: "#\/components\/schemas\/([A-Za-z0-9_]+)"/);
      const types = typeOf(text);
      props[key] = {
        types,
        nullable: types ? types.includes("null") : false,
        ref: ref ? ref[1] : null,
        additional: /additionalProperties: \{ type: integer/.test(text),
        minimum: (text.match(/minimum: (\d+)/) || [])[1],
      };
    });
  }
  return { required, props };
}

const problems = [];
const fail = (path, msg) => problems.push(`${path}: ${msg}`);

function checkType(path, value, prop) {
  if (value === null) {
    if (!prop.nullable) fail(path, "null where the schema does not allow it");
    return;
  }
  const types = (prop.types || []).filter((t) => t !== "null");
  const ok = types.some((t) => {
    if (t === "integer") return Number.isInteger(value);
    if (t === "number") return typeof value === "number";
    if (t === "string") return typeof value === "string";
    if (t === "array") return Array.isArray(value);
    if (t === "object") return typeof value === "object" && !Array.isArray(value);
    return false;
  });
  if (types.length > 0 && !ok) {
    fail(path, `expected ${types.join("|")}, got ${JSON.stringify(value)}`);
    return;
  }
  if (prop.minimum !== undefined && typeof value === "number" && value < Number(prop.minimum)) {
    fail(path, `${value} is below minimum ${prop.minimum}`);
  }
}

function validate(path, value, name) {
  const schema = parseSchema(name);
  if (!schema) return fail(path, `schema ${name} not found in openapi.yaml`);
  if (typeof value !== "object" || value === null || Array.isArray(value)) return fail(path, "expected an object");
  for (const key of schema.required) {
    if (!(key in value)) fail(path, `required field "${key}" is missing`);
  }
  for (const [key, val] of Object.entries(value)) {
    const prop = schema.props[key];
    if (!prop) {
      fail(path, `field "${key}" is not in schema ${name}`);
      continue;
    }
    const at = `${path}.${key}`;
    checkType(at, val, prop);
    if (Array.isArray(val) && prop.ref) {
      val.forEach((item, i) => validate(`${at}[${i}]`, item, prop.ref));
    }
    if (prop.additional && val && typeof val === "object") {
      for (const [k, n] of Object.entries(val)) checkType(`${at}.${k}`, n, { types: ["integer"], minimum: "0" });
    }
  }
}

function noUserIds(path, value) {
  if (Array.isArray(value)) value.forEach((v, i) => noUserIds(`${path}[${i}]`, v));
  else if (value && typeof value === "object") {
    for (const [k, v] of Object.entries(value)) {
      if (USER_KEY.test(k)) fail(`${path}.${k}`, "user id field must never appear in analytics responses");
      noUserIds(`${path}.${k}`, v);
    }
  }
}

function unitRange(path, v) {
  if (v !== null && (typeof v !== "number" || v < 0 || v > 1)) fail(path, `${v} is not between 0 and 1`);
}

const { funnel, dropoff, segments } = fixture;
for (const [name, body] of Object.entries(fixture)) noUserIds(name, body);

validate("funnel", funnel, "AnalyticsFunnel");
for (const [i, s] of (funnel.steps || []).entries()) {
  const at = `funnel.steps[${i}]`;
  if (s.completed > s.entered) fail(at, `completed ${s.completed} is above entered ${s.entered}`);
  unitRange(`${at}.conversion`, s.conversion);
  if ((s.entered === 0) !== (s.conversion === null)) fail(at, "conversion must be null exactly when entered is 0");
  else if (s.conversion !== null && Math.abs(s.conversion - s.completed / s.entered) > 1e-9) {
    fail(at, "conversion is not completed / entered");
  }
}

validate("dropoff", dropoff, "AnalyticsDropOff");
for (const [i, r] of (dropoff.rows || []).entries()) {
  const at = `dropoff.rows[${i}]`;
  if (r.dropOffUsers !== r.fromUsers - r.toUsers) fail(at, "dropOffUsers is not fromUsers - toUsers");
  if (r.toUsers > r.fromUsers) fail(at, "toUsers is above fromUsers");
  unitRange(`${at}.conversionRate`, r.conversionRate);
  if ((r.fromUsers === 0) !== (r.conversionRate === null)) fail(at, "conversionRate must be null exactly when fromUsers is 0");
}

validate("segments", segments, "AnalyticsSegments");
for (const name of SEGMENTS) {
  if (!(name in (segments.counts || {}))) fail("segments.counts", `segment "${name}" is missing`);
}
for (const key of Object.keys(segments.counts || {})) {
  if (!SEGMENTS.includes(key)) fail("segments.counts", `unknown segment "${key}"`);
}
for (const key of Object.keys(segments.dayBasisCounts || {})) {
  if (!DAY_BASES.includes(key)) fail("segments.dayBasisCounts", `unknown day basis "${key}"`);
}

if (problems.length > 0) {
  console.error("analytics fixture check failed:");
  for (const problem of problems) console.error(`  - ${problem}`);
  process.exit(1);
}
