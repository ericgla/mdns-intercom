// Loaded as a blocking script so the saved theme applies before the first paint.
(() => {
  const key = 'intercom-theme';
  const system = matchMedia('(prefers-color-scheme: dark)');
  let choice = 'dark';
  // Storage throws when the browser blocks site data; the picker still works without it.
  try { choice = localStorage.getItem(key) ?? choice; } catch {}
  if (!['system', 'light', 'dark'].includes(choice)) choice = 'dark';

  function apply() {
    const dark = choice === 'dark' || (choice === 'system' && system.matches);
    document.documentElement.classList.toggle('dark', dark);
    document.querySelector('meta[name="theme-color"]').content = dark ? '#131416' : '#f2f2f2';
  }

  apply();
  system.addEventListener('change', apply);
  window.intercomTheme = {
    get: () => choice,
    set(value) {
      choice = value;
      try { localStorage.setItem(key, value); } catch {}
      apply();
    },
  };
})();
