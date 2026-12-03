document.addEventListener('DOMContentLoaded', async () => {
  const printBtn = document.getElementById('btnPrintBook');
  if (printBtn) {
    printBtn.addEventListener('click', () => window.print());
  }
  if (window.renderMathInElement) {
    renderMathInElement(document.body, {
      delimiters: [
        {left: '$$', right: '$$', display: true},
        {left: '\\(', right: '\\)', display: false},
        {left: '\\[', right: '\\]', display: true}
      ],
      throwOnError: false
    });
  }
  if (window.mermaid) {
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
    const nodes = Array.from(document.querySelectorAll('.mermaid-container .mermaid'));
    if (nodes.length > 0 && typeof window.mermaid.run === 'function') {
      try { await window.mermaid.run({ nodes }); } catch (_) {}
    }
  }
});
