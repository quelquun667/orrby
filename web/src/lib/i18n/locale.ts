import { getLocale, locales, setLocale, type Locale } from '#lib/paraglide/runtime.js';

export { getLocale, locales, setLocale, type Locale };

/** Each language in its own name, as language pickers show them. */
export const LOCALE_NAMES: Record<Locale, string> = {
	en: 'English',
	fr: 'Français'
};

/** Screen readers and hyphenation follow <html lang>. */
export function applyDocumentLanguage(): void {
	document.documentElement.lang = getLocale();
}
