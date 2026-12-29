addEventListener("keydown", event => {
  if (event.key === "Escape" && !event.defaultPrevented) parent.postMessage("qwork:escape", "*");
});
new ResizeObserver(() => parent.postMessage({qworkHeight: document.body.offsetHeight + 20}, "*")).observe(document.body);

(async () => {
  const source = document.getElementById("source");
  try {
    mermaid.initialize({ startOnLoad: false, securityLevel: "strict", suppressErrorRendering: true });
    const { svg } = await mermaid.render("diagram", source.textContent);
    const output = document.createElement("div");
    output.innerHTML = svg;
    source.replaceWith(output);
  } catch {
    source.before("Could not render this Mermaid diagram.");
  }
})();
