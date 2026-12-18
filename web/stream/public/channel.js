if (location.hostname.includes('-beta')) {
  const brand = document.querySelector('.brand-link, .brand-row h1');
  const badge = document.createElement('small');
  badge.textContent = 'Beta';
  badge.style.cssText = 'margin-inline-start:4px;padding:1px 5px;border:1px solid currentColor;border-radius:6px;font:500 10px/1.3 system-ui;opacity:.7;vertical-align:middle';
  brand.append(badge);
  if (brand.hasAttribute('aria-label')) brand.setAttribute('aria-label', 'Mypeless Beta');

  // The public release feed still distributes stable builds.
  const downloads = document.querySelector('#hero-download-btn, .dl-page-title');
  if (downloads) {
    const note = document.createElement('small');
    note.textContent = '正式版下载 · Stable downloads';
    downloads.after(note);
  }
}
