import FolderIcon from '@lucide/svelte/icons/folder';
import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
import HouseIcon from '@lucide/svelte/icons/house';
import KeyboardIcon from '@lucide/svelte/icons/keyboard';
import PaletteIcon from '@lucide/svelte/icons/palette';
import Trash2Icon from '@lucide/svelte/icons/trash-2';
import UploadIcon from '@lucide/svelte/icons/upload';
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import type { AddedAddon } from '#lib/api/types.ts';
import { addonIcon } from '#lib/addons/icons.ts';
import { commands as addonCommands } from '#lib/addons/registry.ts';
import { pickFiles, pickFilesTo, startCreateFolder } from '#lib/files/actions-gate.ts';
import {
	action_new_folder,
	action_send_files,
	nav_home,
	nav_my_files,
	nav_trash,
	palette_cmd_shortcuts,
	palette_cmd_storage,
	palette_cmd_theme
} from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import { theme } from '#lib/theme/theme.svelte.ts';
import type { UploadTarget } from '#lib/upload/index.ts';
import type { PaletteCommand } from './model.ts';

/*
 * The commands of the palette. The shell's own come first, then the ones a
 * component brings through the registry. A command that cannot work where the
 * person is does not show: "New folder" needs a folder they may change on
 * screen, "Upload" a place to put the files.
 */

/** What decides which commands are offered. */
export interface CommandContext {
	/** A folder or space root is on screen (the explorer's routes). */
	onExplorer: boolean;
	/** The folder on screen can be changed. */
	mayChange: boolean;
	/** Files can be sent to the folder on screen. */
	mayUpload: boolean;
	/** The root of "My files", where an upload from another page goes; null until the spaces are known. */
	uploadRoot: UploadTarget | null;
	added: readonly AddedAddon[];
}

/** Words that find a command whatever the language of the screen. */
const WORDS = {
	newFolder: ['new folder', 'nouveau dossier', 'create', 'creer', 'mkdir'],
	upload: ['upload', 'envoyer', 'televerser', 'send', 'ajouter', 'add'],
	home: ['home', 'accueil', 'start', 'debut'],
	files: ['files', 'fichiers', 'my files', 'mes fichiers', 'documents'],
	trash: ['trash', 'corbeille', 'bin', 'deleted', 'supprimes'],
	storage: ['storage', 'stockage', 'space', 'espace', 'disk', 'disque', 'quota'],
	theme: ['theme', 'dark', 'light', 'sombre', 'clair', 'mode', 'apparence'],
	shortcuts: ['shortcuts', 'raccourcis', 'keyboard', 'clavier', 'keys', 'aide', 'help']
} as const;

// Every caller passes a resolved route.
/* eslint-disable svelte/no-navigation-without-resolve */
const go = (href: string) => () => goto(href);
/* eslint-enable svelte/no-navigation-without-resolve */

export function paletteCommands(context: CommandContext): PaletteCommand[] {
	const list: PaletteCommand[] = [];
	if (context.onExplorer && context.mayChange) {
		list.push({
			id: 'new-folder',
			label: action_new_folder(),
			keywords: WORDS.newFolder,
			icon: FolderPlusIcon,
			run: startCreateFolder
		});
	}
	if (context.onExplorer ? context.mayUpload : context.uploadRoot !== null) {
		const target = context.onExplorer ? null : context.uploadRoot;
		list.push({
			id: 'upload',
			label: action_send_files(),
			keywords: WORDS.upload,
			icon: UploadIcon,
			run: () => (target ? pickFilesTo(target) : pickFiles())
		});
	}
	list.push(
		{
			id: 'go-home',
			label: nav_home(),
			keywords: WORDS.home,
			icon: HouseIcon,
			run: go(resolve('/(app)'))
		},
		{
			id: 'go-files',
			label: nav_my_files(),
			keywords: WORDS.files,
			icon: FolderIcon,
			run: go(resolve('/(app)/files'))
		},
		{
			id: 'go-trash',
			label: nav_trash(),
			keywords: WORDS.trash,
			icon: Trash2Icon,
			run: go(resolve('/(app)/trash'))
		},
		{
			id: 'go-storage',
			label: palette_cmd_storage(),
			keywords: WORDS.storage,
			icon: HardDriveIcon,
			run: go(resolve('/(app)/storage'))
		},
		{
			id: 'toggle-theme',
			label: palette_cmd_theme(),
			keywords: WORDS.theme,
			icon: PaletteIcon,
			run: () => theme.set(theme.resolved === 'dark' ? 'light' : 'dark')
		},
		{
			id: 'show-shortcuts',
			label: palette_cmd_shortcuts(),
			keywords: WORDS.shortcuts,
			icon: KeyboardIcon,
			run: () => {
				shell.helpOpen = true;
			}
		}
	);
	for (const { addon, command } of addonCommands(context.added)) {
		list.push({
			id: `${addon}:${command.id}`,
			label: command.label(),
			keywords: command.keywords ?? [],
			icon: addonIcon(context.added.find((a) => a.id === addon)?.menu[0]?.icon ?? ''),
			run: command.run
		});
	}
	return list;
}
