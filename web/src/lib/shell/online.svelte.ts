/** The part of `window` the connection watcher needs; a test gives a fake one. */
export interface ConnectionSource {
	addEventListener(type: 'online' | 'offline', listener: () => void): void;
	removeEventListener(type: 'online' | 'offline', listener: () => void): void;
	navigator: { onLine: boolean };
}

/**
 * Whether the browser says it has a network. It is only a hint (a captive
 * portal looks online), but "offline" is reliable, which is all the banner
 * needs: say so, and say that uploads wait.
 */
export class Connection {
	/** How long "back online" stays on screen. */
	static readonly BACK_MS = 3000;

	online = $state(true);
	/** True for a moment after the network came back, so the page can say so. */
	justBack = $state(false);

	#timer: ReturnType<typeof setTimeout> | undefined;

	start(source: ConnectionSource): () => void {
		this.online = source.navigator.onLine;
		const goOffline = () => {
			clearTimeout(this.#timer);
			this.justBack = false;
			this.online = false;
		};
		const goOnline = () => {
			if (this.online) return;
			this.online = true;
			this.justBack = true;
			clearTimeout(this.#timer);
			this.#timer = setTimeout(() => (this.justBack = false), Connection.BACK_MS);
		};
		source.addEventListener('offline', goOffline);
		source.addEventListener('online', goOnline);
		return () => {
			clearTimeout(this.#timer);
			source.removeEventListener('offline', goOffline);
			source.removeEventListener('online', goOnline);
		};
	}
}

export const connection = new Connection();
