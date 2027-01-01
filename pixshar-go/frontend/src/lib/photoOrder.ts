interface PlacedPhoto {
  id: string;
  createdAt: string;
  uploadPosition: number;
}

/** The server's albumPhotoOrder, for photos that arrive one by one in processing order. */
export function byAlbumOrder(a: PlacedPhoto, b: PlacedPhoto): number {
  if (a.createdAt !== b.createdAt) return a.createdAt < b.createdAt ? 1 : -1;
  return a.uploadPosition - b.uploadPosition || (a.id < b.id ? -1 : 1);
}
