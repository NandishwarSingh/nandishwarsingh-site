// The chat on /ask/. A question goes to /api/ask, which answers from what
// this site says about me; the answer streams back and MorphScreen's web SDK
// draws it as it arrives. The conversation lives only in this page.
import { createAnswer, loadCore } from "/ask/morphscreen-0.1.1.js";

const form = document.getElementById("ask");
const input = document.getElementById("q");
const send = form.querySelector("button");
const thread = document.getElementById("thread");
const suggestions = document.getElementById("sug");

const core = loadCore("/ask/morphscreen-0.1.1.wasm");
const history = [];
const kept = 6; // the last three questions and answers go with each new one
let busy = false;

form.addEventListener("submit", (e) => {
  e.preventDefault();
  ask(input.value);
});
input.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    ask(input.value);
  }
});
for (const b of suggestions.querySelectorAll("button")) {
  b.addEventListener("click", () => ask(b.textContent));
}

function line(tag, cls, text) {
  const el = document.createElement(tag);
  el.className = cls;
  if (text) el.textContent = text;
  thread.append(el);
  return el;
}

async function ask(text) {
  text = text.trim();
  if (!text || busy) return;
  busy = true;
  send.disabled = true;
  suggestions.hidden = true;
  input.value = "";

  line("p", "q", text);
  const holder = line("div", "a wait");
  holder.setAttribute("aria-busy", "true");
  history.push({ role: "user", content: text });

  const draw = async () => createAnswer(holder, { core: await core, imageHosts: [location.host], onAction });
  let answer = null;
  let full = "";
  try {
    // Ask now; MorphScreen's core may still be loading on a first visit.
    const asked = fetch("/api/ask", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ messages: history.slice(-kept) }),
    });
    asked.catch(() => {}); // handled below; keeps an early failure from logging as uncaught
    answer = await draw();
    const res = await asked;
    if (!res.ok) throw new Error((await res.json().catch(() => null))?.error || "Something went wrong. Try again in a minute.");
    for await (const ev of events(res.body)) {
      if (ev.error) throw new Error(ev.error);
      if (ev.text) {
        holder.classList.remove("wait");
        full += ev.text;
        answer.push(ev.text);
      }
      if (ev.repaired) {
        // The API fixed lines that broke a rule: draw the fixed answer instead.
        answer.destroy();
        holder.replaceChildren();
        answer = await draw();
        answer.push(ev.repaired);
        full = ev.repaired;
      }
    }
    answer.end();
    history.push({ role: "assistant", content: full });
  } catch (err) {
    answer?.end();
    history.pop();
    if (!full) holder.remove();
    line("p", "e", err.message);
  } finally {
    holder.classList.remove("wait");
    holder.setAttribute("aria-busy", "false");
    busy = false;
    send.disabled = false;
  }
}

function onAction(action) {
  if (action.type === "ask") ask(action.text);
}

// events reads the server-sent events /api/ask streams: one JSON object a line.
async function* events(body) {
  const reader = body.pipeThrough(new TextDecoderStream()).getReader();
  let buf = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    buf += value;
    let end;
    while ((end = buf.indexOf("\n\n")) >= 0) {
      const event = buf.slice(0, end);
      buf = buf.slice(end + 2);
      for (const l of event.split("\n")) {
        if (l.startsWith("data: ")) yield JSON.parse(l.slice(6));
      }
    }
  }
}
