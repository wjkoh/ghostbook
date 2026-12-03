(async function() {
  document.body.style.background = '#ffffff';
  if (!window.mermaid) return;
  window.mermaid.initialize({
    startOnLoad: false,
    theme: 'neutral',
    fontFamily: '"Source Sans 3", -apple-system, BlinkMacSystemFont, sans-serif',
    securityLevel: 'strict',
    flowchart: {
      useMaxWidth: true,
      htmlLabels: true,
      wrappingWidth: 280,
      subGraphTitleMargin: { top: 8, bottom: 16 }
    }
  });
  var el = document.getElementById('standaloneMermaidPre');
  if (!el) return;
  try {
    if (typeof window.mermaid.run === 'function') {
      await window.mermaid.run({ nodes: [el] });
    } else if (typeof window.mermaid.init === 'function') {
      window.mermaid.init(undefined, [el]);
    }
  } catch (_) {}
})();
