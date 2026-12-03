import { SvelteSet } from 'svelte/reactivity';
import { api } from '#lib/api/index.ts';
import type { Task } from '#lib/api/types.ts';
import { isActive, mergeTasks, POLL_MS, retryDelay, shouldPoll } from './model.ts';

/*
 * The account's tasks in the Activity panel (#228). The panel starts it:
 * one look at the server, then a poll every POLL_MS only while a task is
 * queued or running. A feature that queues a task (Convert, #229) calls
 * `refresh()` once it is created, which starts the polling again.
 *
 * The polling sleeps in a hidden tab and a look is taken when the tab comes
 * back (a task queued from another tab or device shows up then). A failed
 * look is retried with a growing delay, but only while there is a reason to
 * ask: a task known to move, or no answer yet.
 *
 * "Clear" only hides a finished task in this browser (the server keeps it
 * a week): the hidden ids are remembered in localStorage when it works.
 */

const DISMISSED_KEY = 'orrby.activity.dismissed';
const DISMISSED_MAX = 200;

function readDismissed(): number[] {
	try {
		const raw = globalThis.localStorage?.getItem(DISMISSED_KEY);
		const ids: unknown = raw ? JSON.parse(raw) : [];
		return Array.isArray(ids) ? ids.filter((id): id is number => Number.isInteger(id)) : [];
	} catch {
		return [];
	}
}

class Activity {
	#tasks = $state<Task[]>([]);
	#dismissed = new SvelteSet<number>(readDismissed());
	#cursor = 0;
	#timer: ReturnType<typeof setTimeout> | undefined;
	#running = false;
	// Failed looks in a row, and whether the server has answered once.
	#failures = 0;
	#answered = false;

	/**
	 * Goes up each time a feature that queued a task wants the panel seen
	 * (`announce`): the panel opens its list when it was folded.
	 */
	announced = $state(0);

	/** The tasks shown, newest first. */
	readonly tasks = $derived(this.#tasks.filter((task) => !this.#dismissed.has(task.id)));
	readonly hasFinished = $derived(this.tasks.some((task) => !isActive(task.state)));

	/** First look at the server; the polling follows while something moves. */
	start(): void {
		if (this.#running) return;
		this.#running = true;
		globalThis.document?.addEventListener('visibilitychange', this.#onVisibility);
		void this.refresh();
	}

	/** A task was just queued (a conversion): look at the server at once and show the panel. */
	announce(): void {
		this.announced++;
		void this.refresh();
	}

	/** Stops the polling and forgets the tasks (the panel goes away, the session ends). */
	stop(): void {
		this.#running = false;
		globalThis.document?.removeEventListener('visibilitychange', this.#onVisibility);
		clearTimeout(this.#timer);
		this.#tasks = [];
		this.#cursor = 0;
		this.#failures = 0;
		this.#answered = false;
	}

	#hidden(): boolean {
		return globalThis.document?.visibilityState === 'hidden';
	}

	#onVisibility = (): void => {
		if (this.#hidden()) clearTimeout(this.#timer);
		else void this.refresh();
	};

	/** Asks for what changed since the last answer, then polls again if a task moves. */
	async refresh(): Promise<void> {
		if (!this.#running) return;
		clearTimeout(this.#timer);
		try {
			const answer = await api.listTasks(this.#cursor || undefined);
			if (!this.#running) return;
			this.#tasks = mergeTasks(this.#tasks, answer.tasks);
			this.#cursor = answer.cursor;
			this.#failures = 0;
			this.#answered = true;
		} catch {
			// The next look tries again, later each time; nothing to tell while it does.
			this.#failures++;
		}
		this.#schedule();
	}

	#schedule(): void {
		clearTimeout(this.#timer);
		if (!this.#running || this.#hidden()) return;
		// A failed look is worth another only while something moves or nothing was ever seen.
		if (!shouldPoll(this.#tasks) && (this.#answered || this.#failures === 0)) return;
		const delay = this.#failures > 0 ? retryDelay(this.#failures) : POLL_MS;
		this.#timer = setTimeout(() => void this.refresh(), delay);
	}

	async cancel(id: number): Promise<void> {
		await api.cancelTask(id);
		await this.refresh();
	}

	async retry(id: number): Promise<void> {
		const task = await api.retryTask(id);
		this.#tasks = mergeTasks(this.#tasks, [task]);
		this.#schedule();
	}

	/** Hides a finished task from the list. */
	clear(id: number): void {
		this.#dismissed.add(id);
		this.#save();
	}

	clearFinished(): void {
		for (const task of this.tasks) if (!isActive(task.state)) this.#dismissed.add(task.id);
		this.#save();
	}

	#save(): void {
		try {
			const ids = [...this.#dismissed].slice(-DISMISSED_MAX);
			globalThis.localStorage?.setItem(DISMISSED_KEY, JSON.stringify(ids));
		} catch {
			// Private window or storage blocked: the list forgets at the next visit.
		}
	}
}

export const activity = new Activity();
