const cdn = "https://cdn.discordapp.com";

/** A Discord CDN avatar URL at `size` px; "" when the user has none. */
export function avatarUrl(
  user: { readonly id: string; readonly avatar: string },
  size = 64,
): string {
  return user.avatar === "" ? "" : `${cdn}/avatars/${user.id}/${user.avatar}.png?size=${size}`;
}

/**
 * Discord's default avatar for a user without one: the discriminator mod 5 on the legacy username
 * system (bots keep one), the ID's timestamp bits mod 6 on the new one.
 */
export function defaultAvatarUrl(id: string, discriminator: string): string {
  const legacy = Number.parseInt(discriminator, 10);
  let index: bigint;
  if (Number.isInteger(legacy) && legacy > 0) {
    index = BigInt(legacy % 5);
  } else {
    try {
      index = (BigInt(id) >> 22n) % 6n;
    } catch {
      index = 0n;
    }
  }
  return `${cdn}/embed/avatars/${index}.png`;
}

/**
 * A person's avatar URL at `size` px (people.Person: `avatar` is the CDN path without the
 * extension, a server avatar's included); Discord's default for one without.
 */
export function personAvatarUrl(
  person: { readonly id: string; readonly avatar: string },
  size = 64,
): string {
  return person.avatar === ""
    ? defaultAvatarUrl(person.id, "0")
    : `${cdn}/${person.avatar}.png?size=${size}`;
}
