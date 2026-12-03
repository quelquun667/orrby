/**
 * The key handler of a menu button that is a plain stand-in while its menu's
 * code loads. Enter and Space press the button (a click) by themselves; the
 * arrow keys also open a menu button (bits-ui does), so they ask as well.
 */
export function openOnArrows(ask: (event?: Event) => void): (event: KeyboardEvent) => void {
	return (event) => {
		if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
		event.preventDefault();
		ask(event);
	};
}
