// Applies the saved theme before the first paint, so a dark page never
// flashes white. Same logic as src/lib/theme/theme.ts (checked by
// theme-init.test.ts). A file, not an inline script, to keep a strict CSP.
(function () {
	var stored = null;
	try {
		stored = localStorage.getItem('orrby-theme');
	} catch {
		// Storage blocked: follow the system.
	}
	var dark =
		stored === 'dark' ||
		(stored !== 'light' && window.matchMedia('(prefers-color-scheme: dark)').matches);
	document.documentElement.classList.toggle('dark', dark);
})();
