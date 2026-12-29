import osmanthus from "../components/Osmanthus.svg?inline";
import { makeLetter, openLetter, phrases, type SampleLetter } from "./letter";

const byID = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T;
const openButton = byID<HTMLButtonElement>("open");
const openLabel = byID("open-label");
const feedback = byID("feedback");
const replyNote = feedback.textContent;
for (const stamp of document.querySelectorAll<HTMLImageElement>("img.postage")) stamp.src = osmanthus;
const resetButton = byID<HTMLButtonElement>("reset");
const online = location.protocol === "https:" || location.protocol === "http:";
for (const link of document.querySelectorAll<HTMLElement>("[data-hosted]")) link.hidden = !online;
for (const note of document.querySelectorAll<HTMLElement>("[data-standalone]")) note.hidden = online;

// A disposable preview opened next to an unfinished form. Direct visits and
// shared links keep their ordinary homepage link. Never read an opener.
if (online && location.hash === "#preview" && history.length === 1) {
  const back = document.querySelector<HTMLAnchorElement>('a[data-hosted][href="/"]');
  back?.addEventListener("click", event => {
    event.preventDefault();
    window.close();
    // Some in-app browsers cannot close a tab. Keep the unfinished form intact.
    back.textContent = "关闭此页返回";
  });
}

let sample: SampleLetter | undefined;
let answer = "";
const sampleURL = byID<HTMLInputElement>("sample-url");
const share = byID<HTMLButtonElement>("share");
let shareAttempt = 0;

// A second tap can land on a different action when the envelope becomes a
// letter or a reply becomes a receipt. Leave keyboard and deliberate taps alone.
let lastTap: { step?: string; when: number; x: number; y: number } | undefined;
document.querySelector("main")?.addEventListener("click", event => {
  if (!event.detail || !(event.target instanceof Element) || !event.target.closest("button")) return;
  const step = document.body.dataset.stage;
  const { timeStamp: when, clientX: x, clientY: y } = event;
  if (lastTap && lastTap.step !== step && when - lastTap.when < 320 &&
      Math.hypot(x - lastTap.x, y - lastTap.y) < 24) {
    event.stopPropagation();
    return;
  }
  lastTap = { step, when, x, y };
}, true);

function stage(name: "sealed" | "letter" | "done", focus = true) {
  ++shareAttempt;
  sampleURL.hidden = true;
  sampleURL.value = "";
  byID("copied").textContent = "";
  share.disabled = false;
  document.body.dataset.stage = name;
  resetButton.hidden = name === "sealed" || (name === "done" && !online);
  for (const section of document.querySelectorAll<HTMLElement>("[data-step]")) {
    section.hidden = section.dataset.step !== name;
  }
  if (focus) {
    byID(name + "-heading").focus({ preventScroll: true });
    window.scrollTo(0, 0);
  }
}

function save(text: string, file: string, type: string) {
  const a = document.createElement("a");
  const url = URL.createObjectURL(new Blob([text], { type }));
  a.href = url;
  a.download = file;
  document.body.append(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 3000);
}

// Keep the verified letter verbatim. The greeting doubles as the reading
// heading, so the first thing announced is the salutation, not a quiz.
function renderLetter(message: string) {
  const body = byID("body");
  body.replaceChildren();
  for (const [index, text] of message.split("\n\n").entries()) {
    const paragraph = document.createElement(index === 0 ? "h1" : "p");
    if (index === 0) {
      paragraph.id = "letter-heading";
      paragraph.tabIndex = -1;
    } else {
      body.append("\n\n");
    }
    paragraph.textContent = text;
    body.append(paragraph);
  }
}

function clearFeedback() {
  feedback.textContent = replyNote;
  delete feedback.dataset.retry;
}

function reset() {
  answer = "";
  sample = undefined;
  byID("body").textContent = "";
  byID("fingerprint").textContent = "";
  clearFeedback();
  byID("error").textContent = "";
  byID("export").hidden = true;
  byID<HTMLDetailsElement>("export").open = false;
  openLabel.textContent = "拆开样信";
  stage("sealed");
}

async function open() {
  if (openButton.disabled) return;
  openButton.disabled = true;
  openLabel.textContent = "正在拆信…";
  byID("error").textContent = "";
  try {
    const letter = await makeLetter();
    const { message, phrase } = await openLetter(letter);
    sample = letter;
    answer = phrase;
    renderLetter(message);
    byID("fingerprint").textContent = letter.fingerprint.toUpperCase().match(/.{4}/g)?.join(" ") ?? "";
    byID("export").hidden = false;
    stage("letter");
  } catch {
    byID("error").textContent = "无法拆信。请用新版浏览器打开 HTTPS 页面或本地文件。";
    openLabel.textContent = "重新尝试";
    byID("error").scrollIntoView({ block: "nearest" });
  } finally {
    openButton.disabled = false;
  }
}

for (const text of phrases) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = text;
  button.addEventListener("click", () => {
    if (answer !== text) {
      feedback.dataset.retry = "true";
      feedback.textContent = "再看看最后一句。";
      feedback.scrollIntoView({ block: "nearest" });
      return;
    }
    clearFeedback();
    stage("done");
  });
  byID("choices").append(button);
}
openButton.addEventListener("click", () => void open());
resetButton.addEventListener("click", reset);
byID("again").addEventListener("click", reset);
byID("show-letter").addEventListener("click", () => {
  stage("letter");
});
share.addEventListener("click", async () => {
  if (!online || share.disabled) return;
  const attempt = ++shareAttempt;
  // Never include a referral, return path, query, fragment or any sample material.
  const url = new URL("/practice", location.origin).href;
  share.disabled = true;
  try {
    await navigator.clipboard.writeText(url);
    if (shareAttempt !== attempt) return;
    sampleURL.hidden = true;
    byID("copied").textContent = "试读链接已复制。";
  } catch {
    if (shareAttempt !== attempt) return;
    byID("copied").textContent = "请手动复制链接。";
    sampleURL.value = url;
    sampleURL.hidden = false;
    sampleURL.focus();
    sampleURL.select();
  } finally {
    if (shareAttempt === attempt) share.disabled = false;
  }
});
byID("download-bundle").addEventListener("click", () => {
  if (sample) save(JSON.stringify(sample.bundle), "AfterGlow-sample-" + sample.fingerprint + ".agbundle.json","application/json");
});
byID("download-card").addEventListener("click", () => {
  if (!sample) return;
  const text = [
    "AfterGlow   /   演示专用卡", "仅用于本次样信，切勿用于正式托付。",
    "使用事先保存的 afterglow-decrypt.html 打开同编号的样信密文。",
    "", "公钥指纹", sample.fingerprint, "", "来源公钥", sample.ownerPublic,
    "", "专属访问密钥", sample.paperKey, "", "正式纸卡与密文包应当分开保管。",
  ].join("\n");
  save(text, "AfterGlow-sample-" + sample.fingerprint + ".txt","text/plain;charset=utf-8");
});
stage("sealed", false);
openButton.disabled = false;
