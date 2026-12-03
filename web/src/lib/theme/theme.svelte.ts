import {
	THEME_STORAGE_KEY,
	parsePreference,
	resolveTheme,
	type ResolvedTheme,
	type ThemePreference
} from './theme';

const DARK_QUERY = '(prefers-color-scheme: dark)';

function readStored(): ThemePreference {
	try {
		return parsePreference(localStorage.getItem(THEME_STORAGE_KEY));
	} catch {
		// Storage can be blocked (private mode, strict settings).
		return 'system';
	}
}

/**
 * The theme of the page. Call `start()` once from the root layout; it keeps
 * <html> in step with the preference and with the OS setting.
 */
class ThemeController {
	preference = $state<ThemePreference>('system');
	#systemDark = $state(false);

	resolved: ResolvedTheme = $derived(resolveTheme(this.preference, this.#systemDark));

	start(): () => void {
		const media = matchMedia(DARK_QUERY);
		this.preference = readStored();
		this.#systemDark = media.matches;
		const onChange = (event: MediaQueryListEvent) => {
			this.#systemDark = event.matches;
		};
		media.addEventListener('change', onChange);
		const stopEffect = $effect.root(() => {
			$effect(() => apply(this.resolved));
		});
		return () => {
			media.removeEventListener('change', onChange);
			stopEffect();
		};
	}

	set(preference: ThemePreference): void {
		try {
			localStorage.setItem(THEME_STORAGE_KEY, preference);
		} catch {
			// Not saved, but the page still switches.
		}
		const change = () => {
			this.preference = preference;
		};
		// A short cross-fade, where the browser supports it.
		if (
			document.startViewTransition &&
			resolveTheme(preference, this.#systemDark) !== this.resolved
		) {
			document.startViewTransition(change);
		} else {
			change();
		}
	}
}

function apply(theme: ResolvedTheme): void {
	const root = document.documentElement;
	root.classList.toggle('dark', theme === 'dark');
}

export const theme = new ThemeController();
