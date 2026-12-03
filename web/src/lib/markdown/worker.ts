/// <reference lib="webworker" />
/**
 * The worker that turns Markdown into HTML away from the page: one message
 * in (the source), one out (the HTML). `offthread.ts` stops it when it takes
 * too long, so that a file built to freeze the parser never freezes the tab.
 */
import { markdownHtml } from './html.ts';

const scope = self as unknown as DedicatedWorkerGlobalScope;

scope.onmessage = (event: MessageEvent<string>) => {
	scope.postMessage(markdownHtml(event.data));
};
