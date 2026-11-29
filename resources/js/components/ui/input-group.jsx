import * as React from 'react';

import { cn } from '@/lib/utils';

/**
 * InputGroup: one bordered field with fixed text before and/or after the input
 * ("demo_" + name, name + ".example.com"). The whole group carries the focus ring, so the
 * inner input never draws its own.
 */
const InputGroup = React.forwardRef(({ className, prefix, suffix, inputClassName, ...props }, ref) => (
  <div
    className={cn(
      'flex h-10 w-full min-w-0 items-center overflow-hidden rounded-md border border-input bg-background ring-offset-background',
      'focus-within:ring-2 focus-within:ring-ring focus-within:ring-offset-2',
      props.disabled && 'cursor-not-allowed opacity-50',
      className,
    )}
  >
    {prefix != null && (
      <span className="flex h-full shrink-0 select-none items-center border-r border-input bg-muted/50 px-3 font-mono text-sm text-muted-foreground">
        {prefix}
      </span>
    )}
    <input
      ref={ref}
      className={cn(
        'h-full min-w-0 flex-1 bg-transparent px-3 text-base outline-none placeholder:text-muted-foreground md:text-sm',
        'focus-visible:outline-none focus-visible:ring-0 focus-visible:ring-offset-0 disabled:cursor-not-allowed',
        inputClassName,
      )}
      {...props}
    />
    {suffix != null && (
      <span className="flex h-full max-w-[55%] shrink-0 select-none items-center truncate border-l border-input bg-muted/50 px-3 font-mono text-xs text-muted-foreground" title={typeof suffix === 'string' ? suffix : undefined}>
        {suffix}
      </span>
    )}
  </div>
));
InputGroup.displayName = 'InputGroup';

export { InputGroup };
