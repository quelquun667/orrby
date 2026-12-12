import { canCopyEntries } from './clipboard.ts';
import { clipboard } from './clipboard.svelte.ts';
import { clipHost } from './clip-host.ts';
import { copyToClipboard, cutToClipboard, handlePaste, writeNamesTo } from './copy.ts';
import { explorer, files } from './explorer.svelte.ts';

/*
 * Copy, Cut and Paste on the explorer's pages (#98), as the app layout hands
 * them over (clip-host.ts) once it has checked the event is for the file list.
 * This module is imported by the explorer's page, so it is fetched with the
 * explorer and not with the first screen; it registers itself as it loads.
 */
clipHost.events = {
	copyKey() {
		if (canCopyEntries(files.targets, explorer.access)) copyToClipboard(files.targets);
	},
	cutKey() {
		cutToClipboard(files.targets);
	},
	clipboardOut(event, cut) {
		if (files.targets.length === 0) return;
		if (cut) {
			if (!explorer.mayChange) return;
			clipboard.cut(files.targets);
		} else if (canCopyEntries(files.targets, explorer.access)) clipboard.copy(files.targets);
		else return;
		writeNamesTo(event, files.targets);
	},
	paste: handlePaste,
	dropCut() {
		if (clipboard.mode !== 'cut' || clipboard.isEmpty) return false;
		clipboard.clear();
		return true;
	},
	clear() {
		clipboard.clear();
	}
};
