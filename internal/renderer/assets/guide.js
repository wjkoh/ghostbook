const BASE_URL = document.body.getAttribute('data-base-url') || window.location.origin;
const MCP_SERVER_NAME = document.body.getAttribute('data-mcp-name') || 'ghostbook';
let CACHED_URL_AUTH_SEGMENT = null;

function captureAndScrubUrlAuthSegment() {
  const pathMatch = window.location.pathname.match(/^\/u\/([^/]+)/);
  if (!pathMatch || !pathMatch[1]) {
    return null;
  }
  let rawSeg = pathMatch[1];
  try {
    rawSeg = decodeURIComponent(pathMatch[1]);
  } catch (_) {
    rawSeg = pathMatch[1];
  }
  if (rawSeg.includes(':')) {
    CACHED_URL_AUTH_SEGMENT = rawSeg;
  }
  if (window.history && typeof window.history.replaceState === 'function') {
    window.history.replaceState(null, '', '/guide' + (window.location.search || '') + (window.location.hash || ''));
  }
  return CACHED_URL_AUTH_SEGMENT;
}

function applyGuideCredentials(authSegment, displayName) {
  const effectiveSeg = (authSegment && authSegment.includes(':'))
    ? authSegment
    : 'you@example.com:<secret-key>';
  const effectiveName = displayName || 'Co-Author';
  const mcpUrl = BASE_URL + '/u/' + effectiveSeg + '/mcp';

  const labelClaude = document.getElementById('labelAuthorClaude');
  if (labelClaude) labelClaude.textContent = effectiveName;
  const claudeMcp = document.getElementById('claudeMcpUrl');
  if (claudeMcp) claudeMcp.textContent = mcpUrl;
  const claudeCli = document.getElementById('claudeCliCmd');
  if (claudeCli) claudeCli.textContent = 'claude mcp add --transport http ' + MCP_SERVER_NAME + ' ' + mcpUrl;
  const chatgptMcp = document.getElementById('chatgptMcpUrl');
  if (chatgptMcp) chatgptMcp.textContent = mcpUrl;
  const geminiWebMcp = document.getElementById('geminiWebMcpUrl');
  if (geminiWebMcp) geminiWebMcp.textContent = mcpUrl;
  const geminiJson = document.getElementById('geminiJsonConfig');
  if (geminiJson) {
    const servers = {};
    servers[MCP_SERVER_NAME] = { serverUrl: mcpUrl };
    geminiJson.textContent = JSON.stringify({ mcpServers: servers }, null, 2);
  }
}

function copyTextFallback(txt) {
  try {
    const ta = document.createElement('textarea');
    ta.value = txt;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch (_) {
    return false;
  }
}

function copyTextFrom(elId, btn) {
  const el = document.getElementById(elId);
  if (!el) return;
  const txt = (el.textContent || '').trim().replace(/^“|”$/g, '');
  const showCopied = () => {
    if (!btn) return;
    if (!btn.dataset.origLabel) {
      btn.dataset.origLabel = btn.textContent;
    }
    btn.textContent = '✓ Copied!';
    if (btn._copyResetTimer) clearTimeout(btn._copyResetTimer);
    btn._copyResetTimer = setTimeout(() => {
      btn.textContent = btn.dataset.origLabel;
      btn._copyResetTimer = null;
    }, 1600);
  };
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    navigator.clipboard.writeText(txt).then(showCopied).catch(() => {
      if (copyTextFallback(txt)) showCopied();
    });
    return;
  }
  if (copyTextFallback(txt)) showCopied();
}

document.addEventListener('DOMContentLoaded', () => {
  document.querySelectorAll('[data-copy-target]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const targetId = btn.getAttribute('data-copy-target');
      if (targetId) copyTextFrom(targetId, btn);
    });
  });
  const rawSeg = captureAndScrubUrlAuthSegment();
  const authName = (document.body.getAttribute('data-auth-name') || '').trim();
  if (rawSeg) {
    applyGuideCredentials(rawSeg, authName || 'Co-Author');
    return;
  }
  applyGuideCredentials('you@example.com:<secret-key>', 'Co-Author');
});
