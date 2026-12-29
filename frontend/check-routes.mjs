// Cross-check production request sites with the Go 1.22+ ServeMux method patterns.
// A route match says nothing about its data contract; the Go and browser suites test those.
import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { resolve } from "node:path";
import { parseSync } from "rolldown/utils";
import assert from "node:assert/strict";

const root = fileURLToPath(new URL("../", import.meta.url));
const read = file => readFileSync(resolve(root, file), "utf8");
const registrations = "backend/internal/server/server.go";
const paths = new Map();
const canonical = p => p.split("?")[0].replace(/\{[\w]+\}/g, "{}");
for (const [i, line] of read(registrations).split("\n").entries()) {
  if (!line.includes('mux.HandleFunc("')) continue;
  if (line.includes('mux.HandleFunc("GET /readyz", func(')) {
    paths.set("GET /readyz", { method:"GET",path:"/readyz",handler:"inline",line:i+1,sources:[] });
    continue;
  }
  if (!line.includes("/api/v1/")) continue;
  const match = line.match(/mux\.HandleFunc\("([A-Z]+) (\/api\/v1\/[^"]+)", .*?s\.(handle\w+)\)/);
  assert(match, "Check unrecognised ServeMux syntax at "+registrations+":"+(i+1));
  const [, method, path, handler] = match;
  const key = method+" "+canonical(path);
  assert(!paths.has(key), "Duplicate "+key);
  paths.set(key, { method, path, handler, line:i+1, sources:[] });
}
assert(paths.size, "Expected ServeMux API registrations");
const errors = [];
function add(method, path, location) {
  const endpoint = paths.get(method+" "+canonical(path));
  if (!endpoint) errors.push(location+" → "+method+" "+path);
  else if (!endpoint.sources.includes(location)) endpoint.sources.push(location);
}

function analyse(file) {
  const text = read(file);
  const parsed = parseSync(file, text);
  assert.equal(parsed.errors.length, 0, "Syntax error in "+file);
  const at = node => file+":"+text.slice(0,node.start).split("\n").length;
  let vars = new Map();
  // Path and HTTP method may use the same ternary condition. Pair only coherent branches.
  function variants(node, env = {}, nested = false) {
    if (node.type === "Identifier" && vars.has(node.name)) {
      return variants(vars.get(node.name), env, nested);
    }
    if (node.type === "Literal" && typeof node.value === "string") return [{ value:node.value, env }];
    if (node.type === "ConditionalExpression") {
      const expr = text.slice(node.test.start,node.test.end);
      const choices = Object.hasOwn(env, expr) ? [env[expr]] : [true, false];
      return choices.flatMap(yes => variants(yes ? node.consequent : node.alternate, {...env,[expr]:yes}, nested));
    }
    if (node.type === "TemplateLiteral") {
      return node.expressions.reduce((rows, part, i) => rows.flatMap(row =>
        variants(part, row.env, true).map(tail => ({
          value:row.value+tail.value+node.quasis[i+1].value.cooked, env:tail.env,
        }))), [{ value:node.quasis[0].value.cooked, env }]);
    }
    if (node.type === "BinaryExpression" && node.operator === "+") {
      return variants(node.left,env,true).flatMap(left =>
        variants(node.right,left.env,true).map(right => ({ value:left.value+right.value, env:right.env })));
    }
    if (nested) return [{ value:"{}", env }];
    throw new Error("Unresolved API expression, extend route checker at "+at(node));
  }
  function visit(node) {
    if (!node || typeof node !== "object" || !node.type) return;
    const parentVars = vars;
    if (node.type === "BlockStatement") vars = new Map(parentVars);
    if (node.type === "VariableDeclarator" && node.id.type === "Identifier") {
      const value = node.init;
      if (value && (value.type === "Literal" && String(value.value).startsWith("/api/v1/") ||
          value.type === "ConditionalExpression" && text.slice(value.start,value.end).includes("/api/v1/"))) {
        vars.set(node.id.name, value);
      } else vars.delete(node.id.name);
    }
    if (node.type === "CallExpression" && ["api","fetch","downloadFile"].includes(node.callee.name)) {
      const [url, options] = node.arguments;
      // api.ts forwards its path argument to fetch and to its session retry code.
      if (!(file === "frontend/src/lib/api.ts" && url.type === "Identifier" && url.name === "path")) {
        const method = node.callee.name === "downloadFile" ? null :
          options?.properties?.find(p => (p.key?.name ?? p.key?.value) === "method")?.value;
        for (const route of variants(url)) {
          for (const verb of method ? variants(method, route.env) : [{value:"GET"}]) {
            add(verb.value, route.value, at(node));
          }
        }
      }
    }
    if (node.type === "JSXAttribute" && node.name.name === "href" && node.value &&
        text.slice(node.value.start,node.value.end).includes("/api/v1/")) {
      for (const url of variants(node.value.expression ?? node.value)) add("GET", url.value, at(node));
    }
    // The generated phone automation is a POST even though the web UI only displays its URL.
    if (node.type === "NewExpression" && node.callee.name === "URL" &&
        node.arguments[0]?.value === "/api/v1/pulse/passive-checkin") add("POST",node.arguments[0].value, at(node));
    for (const child of Object.values(node)) {
      if (Array.isArray(child)) child.forEach(visit);
      else if (child && typeof child === "object" && child.type) visit(child);
    }
    vars = parentVars;
  }
  visit(parsed.program);
}

for (const file of readdirSync(resolve(root, "frontend/src"), {recursive:true}).sort()) {
  if (/\.tsx?$/.test(file) && !/\.(test|spec|d)\.tsx?$/.test(file)) analyse("frontend/src/"+file);
}
for (const [i,line] of read("frontend/practice.html").split("\n").entries()) {
  for (const match of line.matchAll(/href="(\/api\/v1\/[^"]+)"/g)) add("GET", match[1], "frontend/practice.html:"+(i+1));
}
if (errors.length) throw new Error("Client routes without matching handlers\n"+errors.join("\n"));
const result = [...paths.values()];
const covered = result.filter(p => p.sources.length);
assert(covered.length, "No website requests found");
if (process.argv.includes("--json")) console.log(JSON.stringify(result,null,2));
else console.log("Route check passed:",covered.flatMap(r=>r.sources).length,"client references,",covered.length,"distinct methods and paths,",result.length,"Go API and readiness registrations.");
