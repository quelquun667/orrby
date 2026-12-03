/*
 * Button styles. Kept out of the .svelte file so they can be unit-tested.
 * Only transform animates (press feedback); colours change at once on hover.
 * Touch screens get a 44 px minimum target.
 *
 * Written by hand rather than with tailwind-variants: the button is on the
 * first screen of every page, and even the lite build of tailwind-variants
 * carried its engine there (about 5 KiB gzip of the opening budget, PLAN
 * 9.2). The classes are the base, then the variant's, then the size's, as
 * `tv()` joined them. Nothing merges them here: button.svelte merges once,
 * with `cn`, which only gives the same result while the classes do not
 * conflict with each other (variants-opening.test.ts checks it).
 */
const BASE = [
	'relative inline-flex shrink-0 cursor-pointer items-center justify-center gap-2 rounded-md text-base font-semibold whitespace-nowrap select-none',
	'transition-transform duration-(--duration-fast) ease-out motion-reduce:transition-none',
	'active:scale-[0.97] motion-reduce:active:scale-100',
	'disabled:pointer-events-none disabled:opacity-50 aria-disabled:pointer-events-none aria-disabled:opacity-50',
	'[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*="size-"])]:size-4'
].join(' ');

const VARIANT = {
	primary: 'bg-primary text-primary-foreground hover:bg-primary/90',
	secondary: 'bg-secondary text-secondary-foreground hover:bg-accent',
	ghost: 'text-foreground hover:bg-accent',
	destructive: 'bg-destructive text-destructive-foreground hover:bg-destructive/90',
	link: 'text-primary-ink underline-offset-4 hover:underline'
};

const SIZE = {
	default: 'h-10 px-4 pointer-coarse:min-h-11 pointer-coarse:min-w-11',
	sm: 'h-8 px-3 pointer-coarse:min-h-11 pointer-coarse:min-w-11',
	icon: 'size-10 pointer-coarse:size-11'
};

export type ButtonVariant = keyof typeof VARIANT;
export type ButtonSize = keyof typeof SIZE;

/** The classes of a button; a variant or size left out is `primary` or `default`. */
export function buttonVariants({
	variant = 'primary',
	size = 'default'
}: { variant?: ButtonVariant; size?: ButtonSize } = {}): string {
	return `${BASE} ${VARIANT[variant]} ${SIZE[size]}`;
}

export const BUTTON_VARIANTS: ButtonVariant[] = [
	'primary',
	'secondary',
	'ghost',
	'destructive',
	'link'
];
export const BUTTON_SIZES: ButtonSize[] = ['default', 'sm', 'icon'];
