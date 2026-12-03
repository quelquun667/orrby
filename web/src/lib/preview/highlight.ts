/**
 * The coloured text of the viewer. `shiki` is loaded only when a text file is
 * opened: its core and the JavaScript regex engine (no WebAssembly) at the
 * first one, then each language on its own, the first time it is needed.
 * One theme serves both the light and the dark mode: it only names CSS
 * variables (`--shiki-*`, defined in the stylesheet of the viewer).
 */
import type { HighlighterCore, ThemedToken } from 'shiki/core';

export type { ThemedToken };

/** A language's grammar, loaded on demand. */
type Loader = () => Promise<unknown>;

const LANGUAGES: Record<string, Loader> = {
	go: () => import('@shikijs/langs/go'),
	javascript: () => import('@shikijs/langs/javascript'),
	jsx: () => import('@shikijs/langs/jsx'),
	typescript: () => import('@shikijs/langs/typescript'),
	tsx: () => import('@shikijs/langs/tsx'),
	json: () => import('@shikijs/langs/json'),
	jsonc: () => import('@shikijs/langs/jsonc'),
	// The HTML grammar pulls in CSS and JavaScript (about 300 KB); the XML one (36 KB)
	// colours the tags, attributes, comments and entities that matter in a viewer.
	html: () => import('@shikijs/langs/xml'),
	css: () => import('@shikijs/langs/css'),
	scss: () => import('@shikijs/langs/scss'),
	markdown: () => import('@shikijs/langs/markdown'),
	python: () => import('@shikijs/langs/python'),
	rust: () => import('@shikijs/langs/rust'),
	c: () => import('@shikijs/langs/c'),
	cpp: () => import('@shikijs/langs/cpp'),
	java: () => import('@shikijs/langs/java'),
	shellscript: () => import('@shikijs/langs/shellscript'),
	yaml: () => import('@shikijs/langs/yaml'),
	toml: () => import('@shikijs/langs/toml'),
	sql: () => import('@shikijs/langs/sql'),
	svelte: () => import('@shikijs/langs/svelte'),
	xml: () => import('@shikijs/langs/xml'),
	diff: () => import('@shikijs/langs/diff'),
	php: () => import('@shikijs/langs/php'),
	ruby: () => import('@shikijs/langs/ruby'),
	lua: () => import('@shikijs/langs/lua'),
	kotlin: () => import('@shikijs/langs/kotlin'),
	swift: () => import('@shikijs/langs/swift'),
	make: () => import('@shikijs/langs/make'),
	docker: () => import('@shikijs/langs/docker')
};

/** The grammar that colours a language, when it is not the language's own. */
export const GRAMMAR_OF: Record<string, string> = { html: 'xml' };

const THEME = 'orrby';

let highlighter: Promise<HighlighterCore> | null = null;

function core(): Promise<HighlighterCore> {
	highlighter ??= (async () => {
		const [
			{ createHighlighterCore, createCssVariablesTheme },
			{ createJavaScriptRegexEngine }
		] = await Promise.all([import('shiki/core'), import('shiki/engine/javascript')]);
		return createHighlighterCore({
			themes: [createCssVariablesTheme({ name: THEME, variablePrefix: '--shiki-' })],
			langs: [],
			engine: createJavaScriptRegexEngine()
		});
	})();
	return highlighter;
}

/** True when a language has a grammar to load. */
export function isHighlighted(language: string): boolean {
	return language in LANGUAGES;
}

/**
 * The coloured tokens of each line of `code`. A language with no grammar
 * gives one plain token per line, so the caller needs no special case.
 */
export async function highlightLines(code: string, language: string): Promise<ThemedToken[][]> {
	const loader = LANGUAGES[language];
	if (!loader) return code.split('\n').map((line) => [plainToken(line)]);
	const shiki = await core();
	const lang = GRAMMAR_OF[language] ?? language;
	if (!shiki.getLoadedLanguages().includes(lang)) {
		const grammar = (await loader()) as {
			default: Parameters<HighlighterCore['loadLanguage']>[0];
		};
		await shiki.loadLanguage(grammar.default);
	}
	return shiki.codeToTokensBase(code, { lang, theme: THEME });
}

function plainToken(content: string): ThemedToken {
	return { content, offset: 0 };
}
