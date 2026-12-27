// Apply the browser preference before the first paint.
const qworkThemes = (() => {
  const key = "qwork.theme";
  const system = matchMedia("(prefers-color-scheme: dark)");
  const themes = new Map(Object.entries({
    default: ["qwork Light", "#f5f5f4", "#1c1917", "#0c0a09", "#78716c"],
    dark: ["qwork Dark", "#18181b", "#fafafa", "#e4e4e7", "#a1a1aa"],
    system: ["System", "#ffffff", "#18181b", "#a1a1aa", "#52525b"],
    ...qworkPalettes,
  }));
  const root = document.documentElement;
  let saved = "default";
  try {
    const id = localStorage.getItem(key);
    if (themes.has(id)) saved = id;
  } catch {}
  let current = saved;

  function rgb(hex) {
    return hex.slice(1).match(/../g).map(pair => parseInt(pair, 16));
  }
  function luminance(color) {
    const [r, g, b] = color.map(c => c / 255).map(c =>
      c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4);
    return .2126 * r + .7152 * g + .0722 * b;
  }
  function mode(bg) {
    return luminance(rgb(bg)) < .179 ? "dark" : "light";
  }
  function mix(a, b, amount) {
    return a.map((c, i) => Math.round(c + (b[i] - c) * amount));
  }

  // Some editor palettes use low-contrast syntax colors. Move them toward
  // the readable endpoint until they also work as labels on raised panels.
  function apply(id) {
    current = id;
    const resolved = id === "system" ? (system.matches ? "dark" : "default") : id;
    const [, background, foreground, primary, secondary] = themes.get(resolved);
    const scheme = mode(background);
    const dark = scheme === "dark";
    const bg = rgb(background);
    const ink = rgb(dark ? "#ffffff" : "#000000");
    const panel = mix(bg, rgb(dark ? "#000000" : "#ffffff"), .18);
    const side = mix(bg, rgb(dark ? "#000000" : "#ffffff"), .42);
    function readable(hex, target = 4.5) {
      const original = rgb(hex);
      for (let step = 0; step <= 20; step++) {
        const color = mix(original, ink, step / 20);
        const l = luminance(color) + .05;
        if ([bg, panel, side].every(surface => {
          const s = luminance(surface) + .05;
          return (dark ? l / s : s / l) >= target;
        })) return color;
      }
      return ink;
    }
    const accent = readable(primary);
    const tokens = {
      bg, panel, side, text: readable(foreground, 7), accent,
      "accent-text": rgb(dark ? "#000000" : "#ffffff"),
      muted: readable(background), secondary: readable(secondary),
      border: mix(bg, ink, .18), "user-bg": mix(bg, accent, .12),
      danger: readable("#dc2626"), success: readable("#15803d"),
      "tool-border": readable("#d97706", 3),
    };
    root.toggleAttribute("data-theme", resolved !== "default");
    root.style.colorScheme = scheme;
    for (const [name, color] of Object.entries(tokens)) {
      if (resolved === "default") root.style.removeProperty("--" + name);
      else root.style.setProperty("--" + name, 'rgb(' + color.join(" ") + ')');
    }
  }
  apply(saved);
  system.addEventListener("change", () => { if (current === "system") apply(current); });

  function picker() {
    const get = name => document.getElementById("theme-" + name);
    const details = get("picker"), search = get("search"), filter = get("filter");
    const options = get("options"), title = get("current");
    const normalize = s => s.normalize("NFD").replace(/[\p{M}\W]/gu, "").toLowerCase();
    function render() {
      const query = normalize(search.value);
      const cards = [];
      for (const [id, [name, bg, fg, accent, secondary]] of themes) {
        if (filter.value && (id === "system" || mode(bg) !== filter.value)) continue;
        if (!normalize(name + " " + id).includes(query)) continue;
        const label = document.createElement("label");
        const radio = document.createElement("input");
        radio.type = "radio";
        radio.name = "theme";
        radio.value = id;
        radio.checked = id === current;
        const swatch = document.createElement("span");
        swatch.style.background = `linear-gradient(90deg, ${bg} 35%, ${fg} 35% 55%, ${accent} 55% 80%, ${secondary} 80%)`;
        label.append(radio, swatch, name);
        cards.push(label);
      }
      options.replaceChildren(...cards);
      options.scrollTop = 0;
      get("count").textContent = cards.length ? cards.length + " of " + themes.size + " themes" : "No matching themes";
    }
    details.ontoggle = () => {
      if (!details.open) return;
      render();
      options.querySelector(":checked")?.scrollIntoView({block: "nearest"});
    };
    search.oninput = filter.onchange = render;
    search.onkeydown = e => { if (e.key === "Enter") e.preventDefault(); };
    options.onchange = e => {
      apply(e.target.value);
      title.textContent = themes.get(current)[0];
    };
    return {
      reset() {
        details.open = false;
        search.value = filter.value = "";
        title.textContent = themes.get(saved)[0];
      },
      restore() { apply(saved); },
      save() {
        if (saved !== current) globalThis.qworkActivity?.("theme");
        saved = current;
        try { localStorage.setItem(key, saved); } catch {}
      },
    };
  }
  return {picker};
})();
