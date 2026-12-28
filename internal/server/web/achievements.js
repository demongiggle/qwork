(() => {
  const get = id => document.getElementById(id);
  const badge = get("xp-badge"), mini = get("xp-mini"), dialog = get("achievements");
  const toggle = get("settings-achievements"), toast = get("xp-toast");
  const preference = "qwork.achievements";
  let enabled = true, current, timer, filter = "All";
  try { enabled = localStorage.getItem(preference) !== "false"; } catch {}
  toggle.checked = enabled;

  // Only these local, static paths and colors are used to construct SVG.
  const marks = [
    ["#50c887", "#126448", "M16 25V15m0 4Q6 20 7 11q9-1 9 8Zm0-3Q16 6 25 7q0 9-9 9Z"],
    ["#33becb", "#115b81", "m22 9-4 9-9 4 4-9zM16 5v1m0 20v1M5 16h1m20 0h1"],
    ["#61acff", "#2448aa", "m6 12 10-5 10 5-10 5zM10 15v6q6 5 12 0v-6m3-2v7"],
    ["#aa83fc", "#5238ab", "M7 21 19 9l4 4-12 12H7zM17 11l4 4M9 7v6m-3-3h6m10 9v6m-3-3h6"],
    ["#ee85c2", "#9e2871", "m16 6 3 6 7 1-5 5 1 7-6-3-6 3 1-7-5-5 7-1z"],
    ["#fe9261", "#b44222", "M11 7h10v7a5 5 0 0 1-10 0zM11 10H7q0 7 5 7m9-7h4q0 7-5 7m-4 2v5m-5 0h10"],
    ["#28bdcc", "#2749ae", "M6 13l5-5h10l5 5-10 12zM6 13h20m-10-5-4 5 4 12 4-12z"],
    ["#ba8afd", "#6a25b0", "M7 11l5 5 4-9 4 9 5-5-2 10H9zm3 13h12"],
    ["#ffae4e", "#ab4214", "m16 6 3 8 8 2-8 3-3 8-3-8-8-3 8-2zM23 6v5m-2.5-2.5h5"],
    ["#ffd45e", "#a05404", "M6 11l6 4 4-8 4 8 6-4-3 11H9zm4 14h12m-6-8v2"]
  ];
  function medal(level, id) {
    const [light, dark, path] = marks[level - 1] || marks[0];
    const span = document.createElement("span");
    span.className = "xp-medal";
    span.style.setProperty("--xp-glow", light);
    span.innerHTML = `<svg viewBox="0 0 32 36" aria-hidden="true">
      <defs><linearGradient id="${id}" x2="0.4" y2="1"><stop stop-color="${light}"/><stop offset="1" stop-color="${dark}"/></linearGradient></defs>
      <path d="M8 23 5 35l6-3 4 3 2-11 2 11 4-3 5 3-4-12" fill="${dark}"/>
      <circle cx="16" cy="16" r="15" fill="url(#${id})"/>
      <circle cx="16" cy="16" r="13" stroke="#fff" stroke-opacity=".48" fill="none"/>
      <path d="${path}" fill="none" stroke="#fff" stroke-width="1.9" stroke-linejoin="round" stroke-linecap="round"/>
    </svg>`;
    return span;
  }

  function node(tag, text, cls) {
    const el = document.createElement(tag);
    el.textContent = text;
    if (cls) el.className = cls;
    return el;
  }
  function meter(value, max) {
    const bar = node("span", "", "xp-meter");
    const fill = node("span", "");
    fill.style.width = (max ? 100 * value / max : 100) + "%";
    bar.append(fill);
    return bar;
  }
  function rank(id) {
    const {level, title, xp, start, next} = current;
    const details = node("span", "", "xp-rank");
    details.append(node("strong", "Lv. " + level + " · " + title),
      node("small", xp + (next ? " / " + next : "") + " XP"), meter(xp - start, next - start));
    return [medal(level, id), details];
  }
  function levelRing({level, xp, next}) {
    const [light, , path] = marks[level - 1] || marks[0];
    const ring = node("span", "", "xp-medal");
    ring.innerHTML = `<svg viewBox="0 0 44 44" aria-hidden="true" style="--xp-glow:${light}">
      <g fill="none" stroke-width="3">
        <circle cx="22" cy="22" r="20" stroke="currentColor" opacity=".18"/>
        <circle cx="22" cy="22" r="20" pathLength="100" transform="rotate(-90 22 22)"
          stroke="var(--xp-glow)" stroke-linecap="round"/>
      </g>
      <circle cx="22" cy="22" r="15.5" class="xp-center"/>
      <path transform="translate(6 6)" d="${path}" fill="none" stroke="white"
        stroke-width="1.7" stroke-linejoin="round" stroke-linecap="round"/>
    </svg>`;
    const percent = next ? Math.min(100, 100 * xp / next) : 100;
    ring.querySelector("[pathLength]").style.strokeDasharray = percent + " 100";
    return ring;
  }
  function sidebarPreview({level, title, xp, next}) {
    const preview = node("span", "", "xp-preview");
    const row = node("span", "Experience", "xp-experience");
    row.append(node("small", xp + (next ? " / " + next : "") + " XP"));
    preview.append(node("strong", "Lv. " + level + " · " + title), row, meter(xp, next),
      node("span", next ? (next - xp) + " XP to next level" : "Highest level reached"));
    return preview;
  }
  badge.onmouseenter = badge.onfocus = () => badge.classList.remove("xp-dismissed");
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && badge.matches(":hover, :focus-visible")) {
      badge.classList.add("xp-dismissed");
    }
  });
  function hint() {
    const {next, nextTitle, xp} = current;
    return next ? (next - xp) + " XP to " + nextTitle : "Highest level reached";
  }
  function showBadge() {
    badge.hidden = mini.hidden = !enabled || !current;
    if (badge.hidden) return;
    badge.style.setProperty("--xp-glow", (marks[current.level - 1] || marks[0])[0]);
    badge.replaceChildren(levelRing(current), node("span", "Lv. " + current.level, "xp-level"), sidebarPreview(current));
    mini.replaceChildren(medal(current.level, "xp-header"));
    mini.title = "Achievements · " + hint();
    const label = "Achievements, level " + current.level + ", " + current.title + ", " + current.xp + " XP";
    badge.setAttribute("aria-label", label + ", " + hint());
    mini.setAttribute("aria-label", label);
  }

  function renderCards() {
    for (const b of get("xp-filters").children) b.setAttribute("aria-pressed", b.textContent === filter);
    const cards = current.cards.filter(c => filter === "All" || c.category === filter);
    get("xp-cards").replaceChildren(...cards.map(c => {
      const item = node("li", "", c.unlocked ? "earned" : "locked");
      const head = node("div", "", "xp-row");
      head.append(node("strong", c.title), node("b", "+" + c.xp + " XP"));
      item.append(head, node("p", c.hint));
      const status = node("div", "", "xp-row");
      status.append(node("small", c.unlocked ? "✓ Unlocked" : c.progress + " / " + c.target));
      if (!c.unlocked) status.append(meter(c.progress, c.target));
      item.append(status);
      return item;
    }));
  }
  function showPanel() {
    const {cards, features, tools} = current;
    const count = cards.filter(c => c.unlocked).length;
    const row = node("div", "", "xp-row");
    row.append(...rank("xp-dialog"));
    const stats = node("div", "", "xp-stats");
    stats.append(node("span", count + " / " + cards.length + " unlocked"),
      node("span", features + (features === 1 ? " feature used" : " features used")), node("span", tools + (tools === 1 ? " tool created" : " tools created")));
    get("xp-summary").replaceChildren(row, node("p", hint()), stats);
    renderCards();
  }
  for (const name of ["All", "Documents", "Analysis", "Tools", "Other"]) {
    const button = node("button", name);
    button.onclick = () => { filter = name; renderCards(); };
    get("xp-filters").append(button);
  }
  badge.onclick = mini.onclick = event => {
    if (event.target.closest(".xp-preview")) return;
    showPanel();
    dialog.showModal();
    dialog.querySelector(".xp-body").scrollTop = 0;
    globalThis.qworkActivity?.("refresh");
  };

  function animateLevelUp(button, previous) {
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    // The current medal stays in flow. Redrawing it also discards any
    // unfinished transition, so no timer can restore an outdated level.
    const icon = (dialog.open ? get("xp-summary") : button).querySelector(".xp-medal");
    const old = (button === badge && !dialog.open
      ? levelRing(previous) : medal(previous.level, "xp-previous")).firstElementChild;
    old.classList.add("xp-previous");
    icon.append(old);
    icon.classList.add("xp-level-up");
    // Hiding and reopening the sidebar must not replay the celebration.
    const animations = icon.getAnimations({subtree: true});
    Promise.allSettled(animations.map(a => a.finished)).then(() => {
      old.remove();
      icon.classList.remove("xp-level-up");
    });
  }

  const donate = get("settings-donate"), unlock = get("donate-unlock");
  const settings = get("settings-page");
  function showUnlock() {
    toast.hidden = true;
    get("donate-level").replaceChildren(medal(current.level, "xp-unlock"),
      node("strong", "Level " + current.level + " · " + current.title));
    unlock.hidden = false;
  }
  get("donate-dismiss").onclick = () => { unlock.hidden = true; };
  get("donate-open").onclick = () => {
    unlock.hidden = true;
    settings.addEventListener("qwork:settings-open", () => {
      donate.scrollIntoView({block: "end"});
      get("donate-heading").focus({preventScroll: true});
    }, {once: true});
    get("btn-settings").click();
  };
  settings.addEventListener("qwork:settings-open", () => {
    unlock.hidden = true;
    // Another tab may have reached the threshold since this page loaded.
    if (donate.hidden) globalThis.qworkActivity?.("refresh");
  });

  function celebrate(previous) {
    const diff = current.xp - previous.xp;
    if (diff <= 0) return;
    const button = get("btn-sidebar").getAttribute("aria-expanded") === "false" ? mini : badge;
    const gain = node("span", "+" + diff + " XP", "xp-gain");
    button.append(gain);
    setTimeout(() => gain.remove(), 1500);
    const earned = new Set(previous.cards.filter(c => c.unlocked).map(c => c.id));
    const added = current.cards.filter(c => c.unlocked && !earned.has(c.id));
    const messages = [];
    if (current.level > previous.level) {
      animateLevelUp(button, previous);
      messages.push("Level " + current.level + " · " + current.title);
    }
    if (added.length) messages.push("Unlocked " + added[0].title + (added.length > 1 ? " and " + (added.length - 1) + " more" : ""));
    if (!messages.length || current.donateUnlocked) return;
    unlock.hidden = true;
    toast.textContent = messages.join("  ·  ");
    toast.hidden = false;
    clearTimeout(timer);
    timer = setTimeout(() => { toast.hidden = true; }, 4000);
  }

  window.addEventListener("qwork:progress", ({detail}) => {
    const previous = current;
    current = detail.progress;
    donate.hidden = !current.donateAvailable;
    showBadge();
    if (dialog.open) showPanel();
    if (enabled && detail.notify) {
      if (current.donateUnlocked) showUnlock();
      if (previous) celebrate(previous);
    }
  });
  settings.addEventListener("close", () => { toggle.checked = enabled; });
  window.addEventListener("qwork:appearance-saved", () => {
    enabled = toggle.checked;
    if (!enabled) unlock.hidden = true;
    try { localStorage.setItem(preference, String(enabled)); } catch {}
    toast.hidden = true;
    showBadge();
  });
  globalThis.qworkActivity?.("refresh");
})();
