// Build the same sample once for the Go embed and once as a standalone file.
// The hosted page retains the app's self-only script policy. No inline JS there.
import { build } from "vite";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const result = await build({
  configFile: false,
  publicDir: false,
  build: {
    write: false, target: "es2022", minify: true,
    lib: {entry:resolve("src/practice/main.ts"), name:"AfterGlowPractice", formats:["iife"]},
  },
});
const chunks = (Array.isArray(result) ? result : [result]).flatMap(item => item.output);
if (chunks.length !== 1 || chunks[0].type !== "chunk") throw new Error("Expected one self-contained practice script");
const js = chunks[0].code.trim().replace(/<\/script/gi, "<\\/script");
const hex = createHash("sha256").update(js).digest("hex").slice(0,16);
const digest = createHash("sha256").update(js).digest("base64");
const file = "assets/practice-" + hex + ".js";
const read = f => readFileSync(f,"utf8");
const uri = (file,mime) => "data:" + mime + ";base64," + readFileSync(file).toString("base64");
const css = read("src/practice/practice.css").replace("../assets/fraunces-latin-600.woff2",uri("src/assets/fraunces-latin-600.woff2","font/woff2"));
const template = read("practice.html")
  .replace('<link rel="stylesheet" href="/src/practice/practice.css">', () => "<style>\n" + css + "</style>")
  .replaceAll("/icon-192.png",uri("public/icon-192.png","image/png"))
  .replace("/favicon.svg",uri("public/favicon.svg","image/svg+xml"));
const tag = '<script type="module" src="/src/practice/main.ts"></script>';
if (!template.includes(tag) || !template.includes("<!-- PRACTICE_POLICY -->")) throw new Error("Practice template has changed");
function render(script,source) {
  const csp = "default-src 'none'; connect-src 'none'; script-src '" + source + "'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'; object-src 'none'";
  return template.replace("<!-- PRACTICE_POLICY -->", '<meta http-equiv="Content-Security-Policy" content="' + csp + '">').replace(tag, () => script);
}
mkdirSync("dist/assets",{recursive:true});
mkdirSync("standalone",{recursive:true});
writeFileSync("dist/"+file,js);
writeFileSync("dist/practice.html",render('<script src="/' + file + '"></script>', "self"));
const notices = ["public/LICENSE.txt","public/Fraunces-OFL.txt","node_modules/hash-wasm/LICENSE"].map(read).join("\n\n");
const offline = render("<script>"+js+"</script>", "sha256-" + digest)
  .replace("</body>", () => "<template id=\"licenses\">\n" + notices.replaceAll("&","&amp;").replaceAll("<","&lt;") + "</template>\n</body>");
writeFileSync("standalone/AfterGlow-Practice.html", offline);
console.log("Practice page and offline sample ready:",file);
