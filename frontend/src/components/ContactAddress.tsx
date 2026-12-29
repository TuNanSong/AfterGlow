/** Keep the domain together on narrow screens without changing the copied address. */
export function ContactAddress({ value, className }: { value: string; className?: string }) {
  const at = value.lastIndexOf("@");
  return (
    <bdi dir="ltr" className={className}>
      {at > 0 ? <>{value.slice(0, at)}<wbr />{value.slice(at)}</> : value}
    </bdi>
  );
}
