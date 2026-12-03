import { paraglideVitePlugin } from '@inlang/paraglide-js';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vitest/config';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { fileURLToPath } from 'node:url';
import { routeNodesOnce } from './scripts/route-nodes.ts';

/** The modules of the mock API: src/lib/api/mock*.ts, mock-teams/, the addons' and the upload mock. */
const MOCK_MODULE =
	/[\\/]src[\\/]lib[\\/](?:api[\\/]mock(?:-[\w-]+)?\.ts|api[\\/]mock-teams[\\/][^\\/]+\.ts|addons[\\/][\w-]+[\\/]mock\.ts|upload[\\/]mock-engine\.ts)$/;

export default defineConfig({
	plugins: [
		// Options live in project.inlang/paraglide.config.ts.
		paraglideVitePlugin({ project: './project.inlang' }),
		tailwindcss(),
		sveltekit({
			compilerOptions: {
				// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
				runes: ({ filename }) =>
					filename.split(/[/\\]/).includes('node_modules') ? undefined : true
			},
			adapter: adapter({ fallback: '200.html' })
		}),
		// A route's modules are loaded once, not on every navigation (#199).
		routeNodesOnce()
	],
	resolve: {
		alias: [
			{
				// micromark decodes named character references with this package,
				// whose "browser" build asks the DOM (`document.createElement`): in
				// the Markdown worker (src/lib/markdown/worker.ts) there is no
				// document, and every file failed to render. Its plain build carries
				// the table of entities and runs anywhere.
				find: /^decode-named-character-reference$/,
				replacement: fileURLToPath(
					new URL(
						'./node_modules/decode-named-character-reference/index.js',
						import.meta.url
					)
				)
			}
		]
	},
	build: {
		// scripts/js-budget.mjs reads it to measure the JS loaded at opening.
		manifest: true,
		rolldownOptions: {
			treeshake: {
				// The in-memory API of `npm run dev:mock` is imported next to the
				// real one and only chosen when VITE_ORRBY_MOCK_API is set. Its
				// modules build their demo state when they load, so the build kept
				// that code in the opening JS of every install. They have no side
				// effect the app needs: what nothing uses is dropped.
				moduleSideEffects: (id) => (MOCK_MODULE.test(id) ? false : undefined)
			}
		}
	},
	server: {
		// `make dev`: the Go API runs on :8080, the UI dev server proxies to it.
		proxy: {
			'/api': 'http://localhost:8080'
		}
	},
	test: {
		expect: { requireAssertions: true },
		projects: [
			{
				extends: './vite.config.ts',
				test: {
					name: 'server',
					environment: 'node',
					include: ['src/**/*.{test,spec}.{js,ts}', 'scripts/**/*.test.ts'],
					exclude: ['src/**/*.svelte.{test,spec}.{js,ts}', 'src/**/*.dom.test.ts']
				}
			},
			{
				// Components mounted in jsdom: dialogs, banners, states.
				extends: './vite.config.ts',
				resolve: { conditions: ['browser'] },
				test: {
					name: 'dom',
					environment: 'jsdom',
					include: ['src/**/*.dom.test.ts'],
					setupFiles: ['src/lib/test/dom-setup.ts']
				}
			}
		]
	}
});
