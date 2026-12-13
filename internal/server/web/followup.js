// Temporary branches live only in this page. Each owns its input, scroll
// position and fetch, independent of the main chat's streaming lifecycle.
function createFollowUps(api) {
  const bar = document.getElementById("follow-tabs");
  const panels = document.getElementById("follow-panels");
  const popup = document.getElementById("follow-prompt");
  const question = popup.querySelector("textarea");
  const tabs = new Set();
  let current, selected, source;

  function button(text, label, click) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = text;
    b.title = label;
    b.setAttribute("aria-label", label);
    b.onclick = click;
    return b;
  }

  function enterToSend(event) {
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      event.target.form.requestSubmit();
    }
  }

  function select(id, tab = null) {
    current = id;
    selected = tab;
    panels.parentElement.classList.toggle("in-follow-up", Boolean(tab));
    const home = button("Main chat", "Main chat", () => select(id));
    home.setAttribute("aria-pressed", String(!tab));
    bar.replaceChildren(home);
    for (const item of tabs) {
      item.panel.hidden = item !== tab;
      if (item.id !== id) continue;
      item.open.setAttribute("aria-pressed", String(item === tab));
      bar.append(item.group);
    }
    bar.hidden = bar.children.length === 1;
    if (tab) {
      tab.group.scrollIntoView({block: "nearest", inline: "nearest"});
      tab.input.focus({preventScroll: true});
    }
  }

  function close(tab) {
    tab.controller?.abort();
    tabs.delete(tab);
    tab.panel.remove();
    tab.group.remove();
    if (current === tab.id) select(current, selected === tab ? null : selected);
  }

  function place() {
    if (!popup.open) return;
    const r = source.icon.getBoundingClientRect();
    const space = innerHeight - popup.offsetHeight - 8;
    popup.style.left = Math.max(8, Math.min(r.left, innerWidth - popup.offsetWidth - 8)) + "px";
    popup.style.top = Math.max(8, Math.min(space, r.bottom + 6 <= space
      ? r.bottom + 6 : r.top - popup.offsetHeight - 6)) + "px";
  }

  function attach(div, id, index, reply, turns = []) {
    const count = turns.length;
    const icon = button("", "Ask a follow-up", () => {
      source = {icon, id, index, reply, turns: turns.slice(0, count)};
      question.value = "";
      popup.showModal();
      place();
      question.focus();
    });
    icon.className = "follow-icon";
    icon.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 18H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2h-9l-5 4zM8 10h8m-4-4v8"/></svg>';
    div.append(icon);
  }

  popup.addEventListener("close", () => { source = null; });
  window.addEventListener("resize", place);
  popup.querySelector("button").onclick = () => popup.close();
  question.onkeydown = enterToSend;
  popup.querySelector("form").onsubmit = event => {
    event.preventDefault();
    const prompt = question.value.trim();
    if (!prompt) return;
    const {id, index, reply, turns} = source;
    popup.close();
    const panel = document.createElement("section");
    panel.className = "follow-panel";
    panel.innerHTML = `<details class="follow-source"><summary>Original reply</summary><div></div></details>
      <div class="follow-messages" aria-live="polite"></div>
      <form><textarea aria-label="Continue follow-up" rows="2" placeholder="Continue this follow-up…"></textarea>
      <button type="submit">Send</button></form>`;
    panel.querySelector(".follow-source div").textContent = reply;
    const group = document.createElement("div");
    const input = panel.querySelector("textarea");
    const tab = {id, index, group, panel, input, turns};
    tab.open = button(prompt, prompt, () => select(id, tab));
    group.append(tab.open, button("×", "Close follow-up: " + prompt, () => close(tab)));
    input.onkeydown = enterToSend;
    input.form.onsubmit = event => {
      event.preventDefault();
      if (tab.controller) return;
      const value = input.value.trim();
      if (!value) return;
      input.value = "";
      ask(tab, value);
    };
    tabs.add(tab);
    panels.append(panel);
    select(id, tab);
    ask(tab, prompt);
  };

  async function ask(tab, prompt) {
    const {panel, id, input} = tab;
    const messages = panel.querySelector(".follow-messages");
    const submit = input.form.querySelector("button");
    const user = document.createElement("div");
    user.className = "msg user";
    user.textContent = prompt;
    const answer = document.createElement("div");
    answer.className = "msg assistant";
    const body = document.createElement("div");
    body.className = "body";
    body.textContent = "Thinking…";
    answer.append(body);
    messages.append(user, answer);
    messages.scrollTop = messages.scrollHeight;
    tab.controller = new AbortController();
    submit.textContent = "Stop";
    submit.type = "button";
    submit.onclick = () => tab.controller?.abort();
    let text = "", buffer = "";
    try {
      const res = await api("/api/sessions/" + encodeURIComponent(id) + "/follow-up", {
        method: "POST", headers: {"Content-Type": "application/json"},
        body: JSON.stringify({index: tab.index, prompt, turns: tab.turns}),
        signal: tab.controller.signal
      });
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      while (true) {
        const {value, done} = await reader.read();
        if (done) throw new Error("Response ended early.");
        const lines = (buffer + value).split("\n");
        buffer = lines.pop();
        for (const line of lines) {
          const part = JSON.parse(line);
          if (part.error) throw new Error(part.error);
          const pinned = messages.scrollHeight - messages.scrollTop - messages.clientHeight < 64;
          if (part.answer) {
            renderAssistant(body, part.answer, {sessionId: id});
            tab.turns.push({question: prompt, answer: part.answer});
            attach(answer, id, tab.index, part.answer, tab.turns);
            if (pinned) messages.scrollTop = messages.scrollHeight;
            return;
          }
          text += part.delta || "";
          body.textContent = text;
          if (pinned) messages.scrollTop = messages.scrollHeight;
        }
      }
    } catch (err) {
      answer.classList.add("error");
      body.textContent = err.name === "AbortError" ? "Stopped." : err.message;
      if (!input.value) input.value = prompt;
    } finally {
      tab.controller = null;
      submit.onclick = null;
      submit.type = "submit";
      submit.textContent = "Send";
    }
  }

  return {attach, select, active: () => Boolean(selected), remove(id) {
    for (const tab of tabs) if (tab.id === id) close(tab);
  }};
}
