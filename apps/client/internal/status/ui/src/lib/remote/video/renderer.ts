// Renderer boundary separating WebCodecs frame output from display surface drawing.

export interface VideoRenderer {
  render(frame: VideoFrame): void | boolean;
  reset(): void;
}

/** Draws decoded VideoFrames to a 2D HTMLCanvasElement and notifies layout on size changes. */
export class CanvasVideoRenderer implements VideoRenderer {
  private getCanvas: () => HTMLCanvasElement | null;
  private onSizeChange: (width: number, height: number) => void;

  constructor(getCanvas: () => HTMLCanvasElement | null, onSizeChange: (width: number, height: number) => void) {
    this.getCanvas = getCanvas;
    this.onSizeChange = onSizeChange;
  }

  render(frame: VideoFrame): boolean {
    try {
      const c = this.getCanvas();
      if (!c) return false;
      const w = frame.displayWidth;
      const h = frame.displayHeight;
      if (c.width !== w || c.height !== h) {
        c.width = w;
        c.height = h;
        this.onSizeChange(w, h);
      }
      const ctx = c.getContext("2d");
      if (!ctx) return false;
      ctx.drawImage(frame, 0, 0);
      return true;
    } finally {
      frame.close();
    }
  }

  reset(): void {
    // Canvas keeps its last good frame until the next generation renders to avoid black flashes.
  }
}
