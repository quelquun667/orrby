/**
 * Theme preference: what the person chose. The resolved theme is what the
 * page shows; "system" follows the operating system.
 *
 * static/theme-init.js repeats this logic in plain JavaScript, so it can run
 * before the first paint; theme-init.test.ts keeps the two in step.
 */

export type ThemePreference = 'light' | 'dark' | 'system';
export type ResolvedTheme = 'light' | 'dark';

export const THEME_STORAGE_KEY = 'orrby-theme';
export const THEME_PREFERENCES: readonly ThemePreference[] = ['light', 'dark', 'system'];

/** Reads a stored value; anything unknown falls back to "system". */
export function parsePreference(value: unknown): ThemePreference {
	return THEME_PREFERENCES.includes(value as ThemePreference)
		? (value as ThemePreference)
		: 'system';
}

export function resolveTheme(
	preference: ThemePreference,
	systemPrefersDark: boolean
): ResolvedTheme {
	if (preference === 'system') return systemPrefersDark ? 'dark' : 'light';
	return preference;
}
