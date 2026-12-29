import letter from "./VaultStationery.letter.svg?no-inline";
import blue from "./VaultStationery.blue.svg?no-inline";
import photo from "./VaultStationery.photo.svg?no-inline";
import book from "./VaultStationery.book.svg?no-inline";
import hero from "./VaultStationery.hero.svg?no-inline";

const illustrations = { letter, blue, photo, book, hero };

type VaultStationeryProps = {
  kind: keyof typeof illustrations;
  className?: string;
};

export function VaultStationery({ kind, className = "" }: VaultStationeryProps) {
  const large = kind === "hero";
  return (
    <img
      src={illustrations[kind]}
      alt=""
      aria-hidden="true"
      width={large ? 226 : 102}
      height={large ? 182 : 80}
      className={`block h-auto w-full ${className}`}
      draggable={false}
      decoding="async"
    />
  );
}
