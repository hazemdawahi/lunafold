/** The name as the brand writes it (docs/brand/lunafold-logo-dark.svg), in the colours of the page: beside the logo. */
export function Wordmark({ className }: { className?: string }) {
  return (
    <svg viewBox="93 6 336 64" aria-hidden="true" data-slot="wordmark" className={className}>
      <g transform="translate(97 4)" fill="none" strokeWidth={9} strokeLinecap="round" strokeLinejoin="round">
        <path
          stroke="currentColor"
          d="M4.5 8.5V59.5H30M41.5 28.5V44A16 16 0 0 0 73.5 44M73.5 28.5V59.5M92.5 28.5V59.5M92.5 44A16 16 0 0 1 124.5 44V59.5M173.5 44A16 16 0 1 1 141.5 44A16 16 0 1 1 173.5 44M173.5 28.5V59.5"
        />
        <path
          stroke="var(--lf-link)"
          d="M198.5 59.5V22A13.5 13.5 0 0 1 212 8.5H215.5M189.5 28.5H212.5M257.5 44A16 16 0 1 1 225.5 44A16 16 0 1 1 257.5 44M274.5 8.5V59.5M323.5 44A16 16 0 1 1 291.5 44A16 16 0 1 1 323.5 44M323.5 8.5V59.5"
        />
      </g>
    </svg>
  );
}
