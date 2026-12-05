// Measures how fast the interface answers, interaction by interaction, with
// the CPU of Chromium slowed down (issue #174). It changes no code of the
// app: it drives a running Orrby the way a person does.
//
//   npm run measure -- --url http://127.0.0.1:8080 --user alex --password '...' --out measures/baseline
//
// Needs the Chromium of the system (no browser is downloaded) and a tree made
// by `node scripts/measure-tree.mjs <mounts dir>`: that tree is the mounted
// writable space "bench" (--space), with 100 folders of 100 files
// (folder-000 .. folder-099), the folder "flat" of 10,000 files, and the
// folder "ops" (6 PNG images, three text files, the folder "aaa-target").
//
// METHOD
//  - Real input: Playwright sends clicks, keys and drags through the
//    DevTools protocol, like a mouse and a keyboard. The CPU is slowed with
//    Emulation.setCPUThrottlingRate (default 4).
//  - Start of an interaction: the `timeStamp` of the input event that
//    triggers it (click, dblclick, keydown, drop, popstate), read by a
//    capture listener on window. That clock is the one of the hardware event,
//    so the time the event waited for a busy main thread counts.
//  - Visible feedback: a condition on the DOM (a selector that shows up or
//    goes away, an attribute that takes a value, a count that changes) is
//    tested on every animation frame (requestAnimationFrame). When it holds,
//    the end time is taken in a message task queued from that frame, that is
//    after the frame was styled, laid out and painted. "Feedback" is the first
//    visible answer (a skeleton, a dialog, the row changing). "Complete" is
//    the answer that holds the result (the new list, the new name); when the
//    two are the same, only one is shown.
//  - INP: a PerformanceObserver of type `event` with durationThreshold 16
//    gives, for each interaction, the duration of its events (input delay +
//    handlers + next paint). The value kept is the longest one that started
//    after the interaction was armed, which is what INP reports for the
//    worst interaction. Under 16 ms the browser reports nothing: shown as
//    "<16".
//  - Each interaction is repeated --reps times (5). The table gives the
//    median and the worst; the JSON also has every value ("values", in the
//    order of the repetitions: the first one is the cold one, with the lazy
//    chunks not loaded yet).
//  - What an interaction changes is put back (rename back, unstar, restore,
//    move back), so the script can be replayed on the same tree.
//  - The desktop profile is 1440x900 with a mouse; the phone profile is
//    390x844 with touch, where a row opens its sheet and the actions are the
//    buttons of that sheet (no Shift selection, no drag and drop).
//  - A value above --timeout (180 s) is a timeout, shown as "timeout".
import { chromium } from 'playwright-core';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';
import { parseArgs } from 'node:util';

const { values: opts } = parseArgs({
	options: {
		url: { type: 'string', default: process.env.ORRBY_URL ?? 'http://127.0.0.1:8080' },
		user: { type: 'string', default: process.env.ORRBY_USER ?? 'alex' },
		password: { type: 'string', default: process.env.ORRBY_PASSWORD ?? '' },
		out: { type: 'string', default: '' },
		reps: { type: 'string', default: '5' },
		throttle: { type: 'string', default: '4' },
		profiles: { type: 'string', default: 'desktop,phone' },
		space: { type: 'string', default: 'bench' },
		only: { type: 'string', default: '' },
		timeout: { type: 'string', default: '180000' },
		chromium: { type: 'string', default: '/usr/bin/chromium' },
		help: { type: 'boolean', default: false }
	}
});

if (opts.help || !opts.password) {
	console.error(
		'usage: node scripts/measure-interactions.mjs --url <orrby> --user <name> --password <pw> [--out <path>]\n' +
			'       [--reps 5] [--throttle 4] [--profiles desktop,phone] [--space bench] [--only <a,b>]'
	);
	process.exit(opts.help ? 0 : 2);
}

const BASE = opts.url.replace(/\/$/, '');
const REPS = Number(opts.reps);
const TIMEOUT = Number(opts.timeout);
/** The folder of 10,000 files takes a minute to draw with the CPU slowed: repeat it less. */
const FLAT_REPS = 3;
/** Waits for things that include drawing 10,000 rows. */
const SLOW = 240000;

const PROFILES = {
	desktop: {
		name: 'desktop',
		phone: false,
		viewport: { width: 1440, height: 900 },
		context: {}
	},
	phone: {
		name: 'phone',
		phone: true,
		viewport: { width: 390, height: 844 },
		context: { isMobile: true, hasTouch: true, deviceScaleFactor: 2 }
	}
};

/* The probe lives in the page: it is serialised by addInitScript. */
function installProbe() {
	const entries = [];
	const po = new PerformanceObserver((list) => {
		for (const e of list.getEntries()) {
			entries.push({
				startTime: e.startTime,
				duration: e.duration,
				interactionId: e.interactionId
			});
		}
	});
	try {
		po.observe({ type: 'event', durationThreshold: 16, buffered: true });
	} catch {
		/* No event timing: INP stays empty. */
	}
	/** @type {any} */
	let armed = null;
	for (const type of ['click', 'dblclick', 'keydown', 'pointerdown', 'drop', 'popstate']) {
		addEventListener(
			type,
			(event) => {
				if (armed && armed.t0 === null && armed.spec.trigger === type) {
					armed.t0 = event.timeStamp;
				}
			},
			true
		);
	}
	const visible = (el) => el.getClientRects().length > 0;
	/** @param {any} cond @param {any} snap */
	function test(cond, snap) {
		if (cond.any) return cond.any.some((c) => test(c, snap));
		if (cond.all) return cond.all.every((c) => test(c, snap));
		const els = Array.from(document.querySelectorAll(cond.sel));
		switch (cond.state ?? 'visible') {
			case 'absent':
				return els.length === 0;
			case 'dimmed':
				return (
					els.length === 0 ||
					els.every((el) => {
						const box = el.closest('li') ?? el;
						return parseFloat(getComputedStyle(box).opacity) < 0.99;
					})
				);
			case 'changed':
				return (els[0]?.textContent ?? '') !== snap[cond.sel];
			case 'countLt':
				return els.length < cond.n;
			default: {
				let found = els.filter(visible);
				if (cond.text)
					found = found.filter((el) => (el.textContent ?? '').includes(cond.text));
				if (cond.attr)
					found = found.filter((el) => el.getAttribute(cond.attr[0]) === cond.attr[1]);
				return found.length > 0;
			}
		}
	}
	function snapshot(cond, snap) {
		if (cond.any || cond.all) for (const c of cond.any ?? cond.all) snapshot(c, snap);
		else if (cond.state === 'changed') {
			snap[cond.sel] = document.querySelector(cond.sel)?.textContent ?? '';
		}
	}
	/** Resolves with the time after the next frame was painted. */
	function afterPaint() {
		return new Promise((resolve) => {
			requestAnimationFrame(() => {
				const channel = new MessageChannel();
				channel.port1.onmessage = () => resolve(performance.now());
				channel.port2.postMessage(0);
			});
		});
	}
	window.__m = {
		arm(spec, timeout) {
			const snap = {};
			snapshot(spec.feedback, snap);
			if (spec.done) snapshot(spec.done, snap);
			const a = {
				spec,
				t0: spec.trigger === 'now' ? performance.now() : null,
				armedAt: performance.now(),
				fb: null,
				done: null,
				pendingFb: false,
				pendingDone: false,
				timedOut: false
			};
			armed = a;
			a.promise = new Promise((resolve) => {
				const tick = () => {
					if (a.t0 !== null) {
						if (a.fb === null && !a.pendingFb && test(spec.feedback, snap)) {
							a.pendingFb = true;
							afterPaint().then((t) => (a.fb = t));
						}
						const doneCond = spec.done ?? spec.feedback;
						if (a.done === null && !a.pendingDone && test(doneCond, snap)) {
							a.pendingDone = true;
							afterPaint().then((t) => (a.done = t));
						}
					}
					if (a.fb !== null && a.done !== null) return resolve();
					if (performance.now() - a.armedAt > timeout) {
						a.timedOut = true;
						return resolve();
					}
					requestAnimationFrame(tick);
				};
				requestAnimationFrame(tick);
			});
		},
		async finish() {
			const a = armed;
			await a.promise;
			// Event timing entries are delivered after the next paint: let them arrive.
			await new Promise((r) => setTimeout(r, 400));
			for (const e of po.takeRecords()) {
				entries.push({
					startTime: e.startTime,
					duration: e.duration,
					interactionId: e.interactionId
				});
			}
			armed = null;
			const inp = entries
				.filter((e) => e.interactionId > 0 && e.startTime >= a.armedAt - 1)
				.reduce((max, e) => Math.max(max, e.duration), 0);
			return {
				triggered: a.t0 !== null,
				feedback: a.fb === null || a.t0 === null ? null : a.fb - a.t0,
				// The result comes at the same time or after the first feedback.
				done:
					a.done === null || a.t0 === null
						? null
						: Math.max(a.done, a.fb ?? a.done) - a.t0,
				inp
			};
		}
	};
}

/** @type {Map<string, {profile: string, id: string, title: string, feedback: (number|null)[], done: (number|null)[], inp: number[]}>} */
const results = new Map();
const skipped = [];
/** The page of the profile running, to leave a heavy screen after a failed step. */
let currentPage = null;

function wanted(id) {
	return !opts.only || opts.only.split(',').some((part) => id.includes(part));
}

/**
 * Arms the probe, runs the action (the input), and records the numbers.
 * `spec`: { trigger, feedback, done? } with conditions on the DOM.
 */
async function measure(page, profile, id, title, spec, action) {
	await page.evaluate(([s, t]) => window.__m.arm(s, t), [spec, TIMEOUT]);
	await action();
	const r = await page.evaluate(() => window.__m.finish());
	const key = `${profile}/${id}`;
	let row = results.get(key);
	if (!row) {
		row = { profile, id, title, feedback: [], done: [], inp: [] };
		results.set(key, row);
	}
	if (!r.triggered) console.warn(`  ${key}: the trigger event ${spec.trigger} never came`);
	row.feedback.push(r.feedback);
	row.done.push(r.done);
	row.inp.push(r.inp);
	console.log(
		`  ${key} #${row.feedback.length}: feedback ${fmt(r.feedback)} ms, complete ${fmt(r.done)} ms, INP ${r.inp || '<16'}`
	);
	return r;
}

function fmt(v) {
	return v === null ? 'timeout' : String(Math.round(v));
}

async function step(profile, id, fn) {
	if (!wanted(id)) return;
	console.log(`[${profile.name}] ${id}`);
	try {
		await fn();
	} catch (error) {
		const message = error instanceof Error ? error.message.split('\n')[0] : String(error);
		console.warn(`  ${profile.name}/${id} failed: ${message}`);
		skipped.push(`${profile.name}/${id}: ${message}`);
		await currentPage?.goto('about:blank').catch(() => {});
	}
}

const rowSel = (title) => `[data-file-row] [title="${title}"]`;

/**
 * The row of `title`. A long list draws only the rows near the screen
 * (#174): when the row is not in the page, the list is scrolled from the top,
 * most of a screen at a time, until it is drawn. Not measured.
 */
async function rowOf(page, title) {
	await page.waitForSelector('[data-file-row]', { timeout: SLOW });
	for (let pass = 0; pass < 5000; pass++) {
		const found = await page.evaluate(
			({ t, pass }) => {
				const row = document
					.querySelector(`[data-file-row] [title="${t}"]`)
					?.closest('[data-file-row]');
				if (row) return { id: row.dataset.entryId };
				let scroller = document.querySelector('[data-file-row]')?.parentElement ?? null;
				while (
					scroller &&
					!(
						scroller.scrollHeight > scroller.clientHeight &&
						/(auto|scroll)/.test(getComputedStyle(scroller).overflowY)
					)
				)
					scroller = scroller.parentElement;
				scroller ??= document.scrollingElement;
				if (!scroller) return { more: false };
				const before = scroller.scrollTop;
				if (pass === 0) scroller.scrollTop = 0;
				else scroller.scrollTop += Math.max(100, scroller.clientHeight * 0.8);
				return { more: pass === 0 || scroller.scrollTop !== before };
			},
			{ t: title, pass }
		);
		if (found.id) return page.locator(`[data-file-row][data-entry-id="${found.id}"]`);
		if (!found.more) break;
		// Two frames: the list hears the scroll, then draws the rows.
		await page.evaluate(
			() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
		);
	}
	// Not in the list (yet): wait for it as before.
	await page.waitForSelector(rowSel(title), { timeout: SLOW });
	const id = await page.evaluate(
		(t) =>
			document.querySelector(`[data-file-row] [title="${t}"]`)?.closest('[data-file-row]')
				?.dataset.entryId,
		title
	);
	return page.locator(`[data-file-row][data-entry-id="${id}"]`);
}

async function api(context, method, path, data) {
	const response = await context.request.fetch(`${BASE}/api/v1${path}`, {
		method,
		headers: { Origin: BASE },
		data
	});
	if (!response.ok()) throw new Error(`${method} ${path}: ${response.status()}`);
	return response.status() === 204 ? null : response.json().catch(() => null);
}

/** Starts from a clean state: nothing starred, nothing in the trash (a run that was cut leaves some). */
async function cleanSlate(context) {
	const favorites = await api(context, 'GET', '/favorites');
	for (const node of favorites?.favorites ?? [])
		await api(context, 'DELETE', `/favorites/${node.id}`);
	const trash = await api(context, 'GET', '/trash');
	for (const node of trash?.items ?? trash?.nodes ?? []) {
		await api(context, 'POST', `/nodes/${node.id}/restore`);
	}
}

async function waitList(page, title) {
	await page.waitForSelector(rowSel(title), { timeout: SLOW });
	await page.waitForTimeout(300);
}

function median(values) {
	const sorted = [...values].sort((a, b) => a - b);
	if (sorted.length === 0) return null;
	const mid = Math.floor(sorted.length / 2);
	return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

function summarize(values) {
	if (values.length === 0) return { median: null, worst: null, first: null };
	if (values.some((v) => v === null)) {
		const ok = values.filter((v) => v !== null);
		return { median: median(ok), worst: null, first: values[0] };
	}
	return { median: median(values), worst: Math.max(...values), first: values[0] };
}

// ---------------------------------------------------------------- the flows

const SKELETON = { sel: '[role="status"][aria-busy="true"]' };

async function openFolderFlow(
	page,
	profile,
	context,
	spaceId,
	name,
	firstTitle,
	prefix,
	titleText
) {
	const reps = name === null ? REPS : Math.min(REPS, FLAT_REPS);
	// First visit: a fresh page each time, so no JS state is kept; then back, then a revisit.
	const open = (target) => (profile.phone ? target.tap() : target.dblclick());
	const trigger = profile.phone ? 'click' : 'dblclick';
	for (let i = 0; i < reps; i++) {
		const folder = name ?? `folder-${String(10 + i).padStart(3, '0')}`;
		await page.goto(`${BASE}/spaces/${spaceId}`);
		await waitList(page, 'flat');
		let target = await rowOf(page, folder);
		await target.scrollIntoViewIfNeeded();
		await measure(
			page,
			profile.name,
			`${prefix}-first`,
			`Open ${titleText}, first visit`,
			{
				trigger,
				feedback: { any: [SKELETON, { sel: rowSel(firstTitle) }] },
				done: { sel: rowSel(firstTitle) }
			},
			() => open(target)
		);
		await measure(
			page,
			profile.name,
			`${prefix}-back`,
			`Back from ${titleText}`,
			{
				trigger: 'popstate',
				feedback: { any: [SKELETON, { sel: rowSel('flat') }] },
				done: { sel: rowSel('flat') }
			},
			() => page.goBack()
		);
		target = await rowOf(page, folder);
		await target.scrollIntoViewIfNeeded();
		await measure(
			page,
			profile.name,
			`${prefix}-revisit`,
			`Open ${titleText}, revisit`,
			{
				trigger,
				feedback: { any: [SKELETON, { sel: rowSel(firstTitle) }] },
				done: { sel: rowSel(firstTitle) }
			},
			() => open(target)
		);
	}
}

/** The action menu of a row: the context menu on a desktop, the sheet on a phone. */
async function openActions(page, profile, row) {
	if (profile.phone) {
		// The sheet may still be open from the step before (starring keeps it).
		if ((await page.getByRole('dialog').count()) === 0) {
			await row.scrollIntoViewIfNeeded();
			await row.tap();
		}
		await page.getByRole('dialog').waitFor();
	} else {
		await row.scrollIntoViewIfNeeded();
		await row.click({ button: 'right' });
		await page.getByRole('menu').waitFor();
	}
}

function actionButton(page, profile, name) {
	return profile.phone
		? page.getByRole('dialog').getByRole('button', { name, exact: true })
		: page.getByRole('menuitem', { name, exact: true });
}

async function closeOverlay(page) {
	await page.keyboard.press('Escape');
	await page.waitForTimeout(250);
}

/**
 * What a folder offers to the interactions that change something. `big` is
 * the folder of 10,000 files, `small` the folder "ops" (ten rows). The
 * change is put back after each measure, so the tree is the same at the end.
 */
function scopes(opsId, flatId) {
	const pad = (n) => String(n).padStart(5, '0');
	return {
		big: {
			id: 'flat',
			label: '10,000 rows',
			folderId: flatId,
			ready: 'item-00000.txt',
			reps: Math.min(REPS, FLAT_REPS),
			name: (i, offset) => `item-${pad(offset + i)}.txt`,
			renamed: (i, offset) => `item-${pad(offset + i)}-renamed.txt`
		},
		small: {
			id: 'small',
			label: '10 rows',
			folderId: opsId,
			ready: 'alpha.txt',
			reps: REPS,
			name: (i) => ['alpha', 'bravo', 'charlie'][i % 3] + '.txt',
			renamed: (i) => ['alpha', 'bravo', 'charlie'][i % 3] + '-renamed.txt'
		}
	};
}

async function changeFlow(page, profile, context, scope) {
	if (!['rename', 'star', 'trash'].some((id) => wanted(`${id}-${scope.id}`))) return;
	await page.goto(`${BASE}/files/${scope.folderId}`);
	await waitList(page, scope.ready);
	const tag = (id) => `${id}-${scope.id}`;
	const label = (text) => `${text} (${scope.label})`;

	await step(profile, tag('rename'), async () => {
		for (let i = 0; i < scope.reps; i++) {
			const oldName = scope.name(i, 40);
			const newName = scope.renamed(i, 40);
			const row = await rowOf(page, oldName);
			await openActions(page, profile, row);
			await measure(
				page,
				profile.name,
				tag('rename-open'),
				label('Rename: open the name dialog'),
				{ trigger: 'click', feedback: { sel: '#entry-name' } },
				() => actionButton(page, profile, 'Rename').click()
			);
			await page.locator('#entry-name').fill(newName);
			await measure(
				page,
				profile.name,
				tag('rename'),
				label('Rename: confirm with Enter'),
				{
					trigger: 'keydown',
					feedback: { sel: '#entry-name', state: 'absent' },
					done: { sel: rowSel(newName) }
				},
				() => page.keyboard.press('Enter')
			);
			// Put the name back, not measured.
			const again = await rowOf(page, newName);
			await openActions(page, profile, again);
			await actionButton(page, profile, 'Rename').click();
			await page.locator('#entry-name').fill(oldName);
			await page.keyboard.press('Enter');
			await page.waitForSelector(rowSel(oldName), { timeout: SLOW });
			await page.waitForSelector('#entry-name', { state: 'detached', timeout: SLOW });
			await page.waitForTimeout(300);
		}
	});

	await step(profile, tag('star'), async () => {
		for (let i = 0; i < scope.reps; i++) {
			const row = await rowOf(page, scope.name(i, 60));
			const id = await row.getAttribute('data-entry-id');
			await openActions(page, profile, row);
			const flag = `[data-entry-id="${id}"] [aria-label="Favorite"]`;
			await measure(
				page,
				profile.name,
				tag('star'),
				label('Star a file (star shown on the row)'),
				{ trigger: 'click', feedback: { sel: flag } },
				() => actionButton(page, profile, 'Add to favorites').click()
			);
			await page.waitForTimeout(400);
			// Unstar, not measured.
			await openActions(page, profile, await rowOf(page, scope.name(i, 60)));
			await actionButton(page, profile, 'Remove from favorites').click();
			await page.waitForSelector(flag, { state: 'detached', timeout: SLOW });
			if (profile.phone) await closeOverlay(page);
			await page.waitForTimeout(400);
		}
	});

	await step(profile, tag('trash'), async () => {
		for (let i = 0; i < scope.reps; i++) {
			const row = await rowOf(page, scope.name(i, 80));
			const id = await row.getAttribute('data-entry-id');
			const entry = `[data-entry-id="${id}"]`;
			await openActions(page, profile, row);
			await measure(
				page,
				profile.name,
				tag('trash'),
				label('Trash a file (row leaves the list)'),
				{
					trigger: 'click',
					feedback: { sel: entry, state: 'dimmed' },
					done: { sel: entry, state: 'absent' }
				},
				() => actionButton(page, profile, 'Move to trash').click()
			);
			const undo = page.getByRole('button', { name: 'Undo', exact: true });
			if (
				await undo.waitFor({ timeout: 8000 }).then(
					() => true,
					() => false
				)
			) {
				await measure(
					page,
					profile.name,
					tag('restore'),
					label('Restore with Undo (row back in the list)'),
					{ trigger: 'click', feedback: { sel: entry } },
					() => undo.click()
				);
			} else {
				// The toast (5 s) was gone before the screen answered: restore through the API, not measured.
				skipped.push(
					`${profile.name}/${tag('restore')}: the Undo toast was gone (trash took over 5 s)`
				);
				await api(context, 'POST', `/nodes/${id}/restore`);
				await page.reload();
				await waitList(page, scope.ready);
			}
			await page.waitForTimeout(600);
		}
	});
}

async function flatFlow(page, profile, context, flatId) {
	if (!['select', 'filter'].some((id) => wanted(id))) return;
	await page.goto(`${BASE}/files/${flatId}`);
	await waitList(page, 'item-00000.txt');
	const list = (n) => `item-${String(n).padStart(5, '0')}.txt`;

	await step(profile, 'select-click', async () => {
		for (let i = 0; i < REPS; i++) {
			const title = list(20 + i * 7);
			const row = await rowOf(page, title);
			await row.scrollIntoViewIfNeeded();
			const id = await row.getAttribute('data-entry-id');
			const spec = {
				trigger: 'click',
				feedback: profile.phone
					? { sel: '[role="dialog"]' }
					: { sel: `[data-entry-id="${id}"]`, attr: ['aria-pressed', 'true'] }
			};
			await measure(
				page,
				profile.name,
				'select-click',
				'Select a file by a click (10,000 rows)',
				spec,
				() => (profile.phone ? row.tap() : row.click())
			);
			if (profile.phone) await closeOverlay(page);
			else await page.keyboard.press('Escape');
			await page.waitForTimeout(150);
		}
	});

	if (!profile.phone) {
		await step(profile, 'select-shift', async () => {
			for (let i = 0; i < REPS; i++) {
				const first = await rowOf(page, list(0));
				await first.click();
				const last = await rowOf(page, list(200 + i));
				await last.scrollIntoViewIfNeeded();
				const id = await last.getAttribute('data-entry-id');
				await page.keyboard.down('Shift');
				await measure(
					page,
					profile.name,
					'select-shift',
					'Select a range with Shift (201 rows of 10,000)',
					{
						trigger: 'click',
						feedback: { sel: `[data-entry-id="${id}"]`, attr: ['aria-pressed', 'true'] }
					},
					() => last.click()
				);
				await page.keyboard.up('Shift');
				await page.keyboard.press('Escape');
				await page.waitForTimeout(150);
			}
			await page.evaluate(() => window.scrollTo(0, 0));
		});
	}

	await step(profile, 'filter', async () => {
		const field = profile.phone ? '#search-phone' : '#search';
		await rowOf(page, list(0));
		for (let i = 0; i < REPS; i++) {
			if (profile.phone) await page.getByRole('button', { name: 'Open the search' }).tap();
			await page.locator(field).focus();
			await measure(
				page,
				profile.name,
				'filter',
				'First keystroke in the folder filter (10,000 rows)',
				{
					trigger: 'keydown',
					// The first row, item-00000, has no 7: it goes when the list is filtered. (A long
					// list draws only the rows near the screen, so their count says nothing, #174.)
					feedback: { sel: rowSel(list(0)), state: 'absent' }
				},
				() => page.keyboard.press('7')
			);
			await page.locator(field).fill('');
			await page.waitForSelector(rowSel(list(0)), { timeout: SLOW });
			if (profile.phone) await page.getByRole('button', { name: 'Close the search' }).tap();
		}
	});
}

async function opsFlow(page, profile, context, opsId) {
	const reset = async () => {
		await page.goto(`${BASE}/files/${opsId}`);
		await waitList(page, 'photo-0.png');
	};
	await reset();

	await step(profile, 'viewer', async () => {
		for (let i = 0; i < REPS; i++) {
			const row = await rowOf(page, `photo-${i}.png`);
			if (profile.phone) {
				await row.tap();
				await page.getByRole('dialog').waitFor();
			} else {
				await row.click();
			}
			const open = profile.phone
				? () =>
						page
							.getByRole('dialog')
							.getByRole('button', { name: 'Open', exact: true })
							.tap()
				: () => row.dblclick();
			await measure(
				page,
				profile.name,
				'viewer-open',
				'Open the viewer on an image',
				{
					trigger: 'click',
					feedback: { sel: '[aria-label="File viewer"]' },
					done: { sel: '[aria-label="File viewer"] img' }
				},
				open
			);
			await measure(
				page,
				profile.name,
				'viewer-close',
				'Close the viewer',
				{
					trigger: 'keydown',
					feedback: { sel: '[aria-label="File viewer"]', state: 'absent' }
				},
				() => page.keyboard.press('Escape')
			);
			await page.waitForTimeout(300);
		}
	});

	await step(profile, 'move', async () => {
		for (let i = 0; i < REPS; i++) {
			await reset();
			const name = ['alpha', 'bravo', 'charlie'][i % 3] + '.txt';
			const row = await rowOf(page, name);
			const id = await row.getAttribute('data-entry-id');
			const entry = `[data-entry-id="${id}"]`;
			const spec = {
				trigger: profile.phone ? 'click' : 'drop',
				feedback: { sel: entry, state: 'dimmed' },
				done: { sel: entry, state: 'absent' }
			};
			if (profile.phone) {
				await openActions(page, profile, row);
				await page
					.getByRole('dialog')
					.getByRole('button', { name: 'Move to…', exact: true })
					.tap();
				await page.getByRole('button', { name: /Open aaa-target/ }).tap();
				await measure(page, profile.name, 'move', 'Move a file into a folder', spec, () =>
					page.getByRole('button', { name: 'Move here', exact: true }).tap()
				);
			} else {
				const target = await rowOf(page, 'aaa-target');
				await measure(
					page,
					profile.name,
					'move',
					'Move a file by drag and drop',
					spec,
					() => row.dragTo(target)
				);
			}
			await page.waitForTimeout(500);
			// Back to the folder it came from, not measured.
			await api(context, 'PATCH', `/nodes/${id}`, { parentId: opsId });
		}
	});

	await step(profile, 'new-folder', async () => {
		await reset();
		for (let i = 0; i < REPS; i++) {
			// A name no run has used: a folder left by a cut run is not in the way.
			const name = `new-${profile.name}-${Date.now()}-${i}`;
			// The N key opens the dialog on both profiles (not measured).
			await page.locator('[data-file-row]').first().focus();
			await page.keyboard.press('n');
			await page.locator('#entry-name').fill(name);
			await measure(
				page,
				profile.name,
				'new-folder',
				'New folder: confirm with Enter (the row shows)',
				{
					trigger: 'keydown',
					feedback: { sel: rowSel(name) },
					done: { sel: '#entry-name', state: 'absent' }
				},
				() => page.keyboard.press('Enter')
			);
			// Gone for good once the server made it, not measured.
			const row = page.locator(`[data-file-row]:has([title="${name}"])`);
			await page.waitForFunction(
				(t) => {
					const id = document
						.querySelector(`[data-file-row] [title="${t}"]`)
						?.closest('[data-file-row]')?.dataset.entryId;
					return id && !id.startsWith('provisional-');
				},
				name,
				{ timeout: SLOW }
			);
			const id = await row.getAttribute('data-entry-id');
			await api(context, 'DELETE', `/nodes/${id}`);
			await api(context, 'DELETE', `/trash/${id}`);
			await reset();
		}
	});

	await step(profile, 'palette-local', async () => {
		// From the folder "ops": its images are on screen, so the palette finds
		// them on the first keystroke, before the server is asked.
		if (profile.phone) {
			// In a folder, the search button of a phone opens the filter of that
			// folder, not the palette (that one is reached from the home page), so
			// there is no local places list to measure; the filter is measured above.
			skipped.push(`${profile.name}/palette-local: no palette in a folder on a phone`);
			return;
		}
		await reset();
		for (let i = 0; i < REPS; i++) {
			await page.keyboard.press('Control+k');
			await page.getByRole('combobox').waitFor();
			await page.keyboard.press('Control+a');
			await page.keyboard.press('Backspace');
			await page.waitForTimeout(400);
			await measure(
				page,
				profile.name,
				'palette-local',
				'First keystroke in the palette, in the folder "ops" (a file on screen is listed)',
				{
					trigger: 'keydown',
					feedback: { sel: '[role="option"]', text: 'photo-' }
				},
				() => page.keyboard.press('p')
			);
			// The rest of "photo", not measured.
			await page.keyboard.type('hoto');
			await page.waitForTimeout(300);
			await page.keyboard.press('Escape');
			await page.waitForTimeout(300);
		}
	});

	await step(profile, 'palette', async () => {
		// From the home page, where the search field of a phone is the palette
		// and no file is on screen: the second keystroke waits for the server.
		await page.goto(`${BASE}/`);
		await page.locator('#home-customize').waitFor();
		for (let i = 0; i < REPS; i++) {
			if (profile.phone)
				await page.getByRole('button', { name: 'Search', exact: true }).first().tap();
			else await page.keyboard.press('Control+k');
			await page.getByRole('combobox').waitFor();
			await page.keyboard.press('Control+a');
			await page.keyboard.press('Backspace');
			await page.waitForTimeout(400);
			await measure(
				page,
				profile.name,
				'palette-first-key',
				'First keystroke in the palette (commands list changes)',
				{
					trigger: 'keydown',
					feedback: { sel: '[role="listbox"]', state: 'changed' }
				},
				() => page.keyboard.press('p')
			);
			await measure(
				page,
				profile.name,
				'palette-results',
				'Second keystroke in the palette: files found by the server',
				{
					trigger: 'keydown',
					feedback: { sel: '[role="option"]', text: 'photo' }
				},
				() => page.keyboard.press('h')
			);
			await page.keyboard.press('Escape');
			await page.waitForTimeout(300);
		}
	});
}

async function homeFlow(page, profile) {
	const customizeShown = profile.phone
		? { sel: '[role="dialog"][data-state="open"]', text: 'Customize the home page' }
		: { sel: 'button', text: 'Done' };
	await step(profile, 'customize', async () => {
		for (let i = 0; i < REPS; i++) {
			await page.goto(`${BASE}/`);
			await page.locator('#home-customize').waitFor();
			await page.waitForTimeout(500);
			await measure(
				page,
				profile.name,
				'customize',
				'Open Customize on the home page',
				{
					trigger: 'click',
					// A phone opens a sheet (a dialog titled "Customize the home page");
					// a wide screen draws the blocks with a header and its Done button.
					feedback: {
						any: [{ sel: '#home-customize[aria-busy="true"]' }, customizeShown]
					},
					done: customizeShown
				},
				() =>
					profile.phone
						? page.locator('#home-customize').tap()
						: page.locator('#home-customize').click()
			);
		}
	});
}

/**
 * The 3D viewer, no budget: opening sphere.glb, then sphere-1M.stl (from
 * `go run ./internal/model3d/samples/cmd`, put in a folder "3d" of the
 * space), until the first picture of the model (its canvas shown). The
 * first repetition also loads the 3D chunk.
 */
async function model3dFlow(page, profile, folderId) {
	if (!folderId) throw new Error('no folder 3d with sphere.glb and sphere-1M.stl');
	await page.goto(`${BASE}/files/${folderId}`);
	for (const [name, id] of [
		['sphere.glb', 'viewer-3d-glb'],
		['sphere-1M.stl', 'viewer-3d-stl-1m']
	]) {
		await waitList(page, name);
		for (let i = 0; i < REPS; i++) {
			const row = await rowOf(page, name);
			if (profile.phone) {
				await row.tap();
				await page.getByRole('dialog').waitFor();
			} else {
				await row.click();
			}
			const open = profile.phone
				? () =>
						page
							.getByRole('dialog')
							.getByRole('button', { name: 'Open', exact: true })
							.tap()
				: () => row.dblclick();
			await measure(
				page,
				profile.name,
				id,
				`Open the 3D viewer on ${name}, until the model is drawn`,
				{
					trigger: 'click',
					feedback: { sel: '[aria-label="File viewer"]' },
					done: {
						sel: '[aria-label="File viewer"] [data-testid="model-view"] canvas:not(.invisible)'
					}
				},
				open
			);
			await page.keyboard.press('Escape');
			await page.waitForSelector('[aria-label="File viewer"]', { state: 'detached' });
			await page.waitForTimeout(300);
		}
	}
}

// --------------------------------------------------------------------- main

async function runProfile(browser, profile) {
	const context = await browser.newContext({
		viewport: profile.viewport,
		locale: 'en-US',
		...profile.context
	});
	await context.addInitScript(installProbe);
	const login = await context.request.post(`${BASE}/api/v1/auth/login`, {
		headers: { Origin: BASE },
		data: { username: opts.user, password: opts.password }
	});
	if (!login.ok()) throw new Error(`login failed: ${login.status()}`);
	const spaces = (await (await context.request.get(`${BASE}/api/v1/spaces`)).json()).spaces;
	const space = spaces.find((s) => s.name === opts.space);
	if (!space) throw new Error(`no space named ${opts.space}`);
	const root = await (
		await context.request.get(`${BASE}/api/v1/spaces/${space.id}/children`)
	).json();
	const idByName = (n) => root.children.find((c) => c.name === n)?.id;
	const flatId = idByName('flat');
	const opsId = idByName('ops');
	if (!flatId || !opsId) throw new Error('the measuring tree is missing (flat, ops)');

	await cleanSlate(context);
	const page = await context.newPage();
	currentPage = page;
	const cdp = await context.newCDPSession(page);
	page.setDefaultTimeout(SLOW);
	await cdp.send('Emulation.setCPUThrottlingRate', { rate: Number(opts.throttle) });
	await page.goto(`${BASE}/spaces/${space.id}`);
	await waitList(page, 'flat');

	await step(profile, 'open-folder', () =>
		openFolderFlow(
			page,
			profile,
			context,
			space.id,
			null,
			'file-0000.txt',
			'open',
			'a folder of 100 files'
		)
	);
	await step(profile, 'open-flat', () =>
		openFolderFlow(
			page,
			profile,
			context,
			space.id,
			'flat',
			'item-00000.txt',
			'flat',
			'a folder of 10,000 files'
		)
	);
	await step(profile, 'viewer-3d', () => model3dFlow(page, profile, idByName('3d')));
	await flatFlow(page, profile, context, flatId);
	const all = scopes(opsId, flatId);
	await changeFlow(page, profile, context, all.small);
	await changeFlow(page, profile, context, all.big);
	await opsFlow(page, profile, context, opsId);
	await homeFlow(page, profile);
	await context.close();
}

function table(profileName) {
	const rows = [...results.values()].filter((r) => r.profile === profileName);
	const lines = [
		'| Interaction | Feedback median | worst | Complete median | worst | INP median | worst |',
		'| --- | ---: | ---: | ---: | ---: | ---: | ---: |'
	];
	const cell = (v, limit) =>
		v === null ? 'timeout' : `${v > limit ? '**' : ''}${Math.round(v)}${v > limit ? '**' : ''}`;
	for (const r of rows) {
		const fb = summarize(r.feedback);
		const done = summarize(r.done);
		const inp = summarize(r.inp);
		const inpCell = (v) => (v === null ? '' : v < 16 ? '<16' : cell(v, 200));
		lines.push(
			`| ${r.title} | ${cell(fb.median, 100)} | ${cell(fb.worst, 100)} | ${cell(done.median, 100)} | ${cell(done.worst, 100)} | ${inpCell(inp.median)} | ${inpCell(inp.worst)} |`
		);
	}
	return lines.join('\n');
}

async function main() {
	const browser = await chromium.launch({
		executablePath: opts.chromium,
		args: ['--no-sandbox', '--headless=new']
	});
	const startedAt = new Date().toISOString();
	try {
		for (const name of opts.profiles.split(',')) {
			const profile = PROFILES[name.trim()];
			if (!profile) throw new Error(`unknown profile ${name}`);
			console.log(
				`== ${profile.name} ${profile.viewport.width}x${profile.viewport.height}, CPU x${opts.throttle}`
			);
			await runProfile(browser, profile);
		}
	} catch (error) {
		console.error(error);
		skipped.push(
			`run stopped: ${error instanceof Error ? error.message.split('\n')[0] : error}`
		);
	} finally {
		await browser.close();
	}

	const json = {
		url: BASE,
		startedAt,
		reps: REPS,
		cpuThrottle: Number(opts.throttle),
		thresholds: { feedbackMs: 100, inpMs: 200 },
		skipped,
		results: [...results.values()].map((r) => ({
			profile: r.profile,
			id: r.id,
			title: r.title,
			feedback: { ...summarize(r.feedback), values: r.feedback },
			complete: { ...summarize(r.done), values: r.done },
			inp: { ...summarize(r.inp), values: r.inp }
		}))
	};
	let md = `# Interaction timings\n\nCPU x${opts.throttle}, ${REPS} repetitions, times in ms; bold is above 100 ms (feedback) or 200 ms (INP). Started ${startedAt}.\n`;
	for (const name of opts.profiles.split(',')) {
		const profile = PROFILES[name.trim()];
		md += `\n## ${profile.name} (${profile.viewport.width}x${profile.viewport.height})\n\n${table(profile.name)}\n`;
	}
	if (skipped.length) md += `\nNot measured:\n\n${skipped.map((s) => `- ${s}`).join('\n')}\n`;
	console.log(`\n${md}`);
	if (opts.out) {
		const base = opts.out.replace(/\.(json|md)$/, '');
		mkdirSync(dirname(base), { recursive: true });
		writeFileSync(`${base}.json`, `${JSON.stringify(json, null, 2)}\n`);
		writeFileSync(`${base}.md`, md);
	}
}

main().catch((error) => {
	console.error(error);
	process.exit(1);
});
