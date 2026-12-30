/** Shown while something loads. */
export function Loading({ what }: { what?: string }) {
  return <p className="text-sm text-mute">Loading{what ? ` ${what}` : ""}…</p>;
}

/** Shown in place of what could not be loaded. */
export function Failed({ message }: { message: string }) {
  return (
    <p role="alert" className="rounded-md border border-bad/40 p-3 text-sm text-bad">
      {message}
    </p>
  );
}
