// Collect the license files from the installed, locked production dependencies.
// Run from any directory after npm ci and go mod download. No network lookups.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const web = join(root, "frontend");
const go = (...args) => execFileSync("go", args, {
  cwd: join(root, "backend"), encoding: "utf8",
  env: { ...process.env, GOPROXY: "off", CGO_ENABLED: "0" },
}).trim();
const read = (path) => readFileSync(path, "utf8").trim();
function notices(name, dir) {
  const files = readdirSync(dir, {withFileTypes:true}).filter(f =>
    f.isFile() && /^(licen[cs]e|copying|notice)(\.|-|$)/i.test(f.name)
  ).map(f => f.name).sort();
  if (!files.length) throw new Error("Missing license for " + name);
  return files.map(f => ["=".repeat(72), name + "  /  " + f, "", read(join(dir,f))].join("\n")).join("\n\n");
}
const lock = JSON.parse(read(join(web, "package-lock.json")));
const webNotices = ["AfterGlow · Third-party notices for the web application and its runtime dependencies"];
for (const [path, info] of Object.entries(lock.packages)) {
  if (!path || info.dev) continue;
  const dir = join(web,path);
  if (JSON.parse(read(join(dir,"package.json"))).version !== info.version) throw new Error("Run npm ci first: " + path);
  webNotices.push(notices(path.slice("node_modules/".length) + " " + info.version, dir));
}
const goRoot = go("env", "GOROOT");
const goNotices = ["AfterGlow · Third-party notices for the Go programs",
  notices("Go standard library",existsSync(join(goRoot, "LICENSE")) ? goRoot : dirname(goRoot))];
const modules = go("list","-deps","-f","{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}","./cmd/...");
for (const line of [...new Set(modules.split("\n").filter(Boolean))].sort()) {
  const [,name,dir] = line.match(/^(\S+ \S+) (.+)$/);
  goNotices.push(notices(name,dir));
}
mkdirSync(join(root, "docs/licenses"), { recursive: true });
writeFileSync(join(root,"docs/licenses/Go-NOTICES.txt"),goNotices.join("\n\n")+"\n");
writeFileSync(join(web,"public/ThirdPartyNotices.txt"),webNotices.join("\n\n")+"\n");
writeFileSync(join(web,"public/Fraunces-OFL.txt"),readFileSync(join(root,"macos/AfterGlowCompanion/Resources/Fraunces-OFL.txt")));
writeFileSync(join(web,"public/LICENSE.txt"),readFileSync(join(root,"LICENSE")));
console.log("Included",goNotices.length-2,"Go modules and",webNotices.length-1,"web packages, plus Fraunces and AfterGlow.");
