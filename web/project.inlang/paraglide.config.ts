import { defineConfig } from '@inlang/paraglide-js';

// Shared by the Vite plugin (dev, build, tests) and `npm run i18n` (type check).
// The project path is not set here: both callers pass it, to find this file.
export default defineConfig({
	outdir: './src/lib/paraglide',
	emitTsDeclarations: true,
	// The saved choice, then the browser's languages, then English.
	strategy: ['localStorage', 'preferredLanguage', 'baseLocale'],
	localStorageKey: 'orrby-locale'
});
