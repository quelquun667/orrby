import Root from '../dialog/dialog.svelte';
import Title from '../dialog/dialog-title.svelte';
import Description from '../dialog/dialog-description.svelte';
import Close from '../dialog/dialog-close.svelte';
import Trigger from '../dialog/dialog-trigger.svelte';
import Content from './sheet-content.svelte';

export {
	Root,
	Title,
	Description,
	Close,
	Trigger,
	Content,
	//
	Root as Sheet,
	Title as SheetTitle,
	Description as SheetDescription,
	Close as SheetClose,
	Trigger as SheetTrigger,
	Content as SheetContent
};
