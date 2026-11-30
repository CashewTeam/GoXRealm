export interface NavVec3 {
  x: number;
  y: number;
  z: number;
}

export interface BotNavWorld {
  readonly geometryVersion: number;
  probeGroundY(x: number, refY: number, z: number, stepClearance?: number): number;
  isPositionBlocked(x: number, baseY: number, z: number, playerHeight?: number, margin?: number): boolean;
  canTraverseSegment(
    fromX: number,
    fromY: number,
    fromZ: number,
    toX: number,
    toZ: number,
    playerHeight?: number,
    margin?: number
  ): { passable: boolean; endY: number };
  findSafePositionNear(
    targetX: number,
    targetY: number,
    targetZ: number,
    preferredDirX: number,
    preferredDirZ: number,
    desiredDist: number,
    playerHeight?: number
  ): NavVec3 | null;
}

export interface BotPathOptions {
  goalRadius?: number;
  playerHeight?: number;
  clearanceMargin?: number;
  cellSize?: number;
  maxExpanded?: number;
  searchPadding?: number;
}

export interface BotPathResult {
  reachable: boolean;
  waypoints: NavVec3[];
}

interface SearchNode {
  key: string;
  ix: number;
  iz: number;
  x: number;
  y: number;
  z: number;
  g: number;
  f: number;
  parent: SearchNode | null;
}

class MinHeap {
  private items: SearchNode[] = [];

  public get size(): number {
    return this.items.length;
  }

  public push(node: SearchNode): void {
    this.items.push(node);
    let idx = this.items.length - 1;
    while (idx > 0) {
      const parentIdx = (idx - 1) >> 1;
      if (this.items[parentIdx].f <= this.items[idx].f) break;
      const tmp = this.items[parentIdx];
      this.items[parentIdx] = this.items[idx];
      this.items[idx] = tmp;
      idx = parentIdx;
    }
  }

  public pop(): SearchNode | undefined {
    const len = this.items.length;
    if (len === 0) return undefined;
    const top = this.items[0];
    const last = this.items.pop()!;
    if (len > 1) {
      this.items[0] = last;
      let idx = 0;
      const half = this.items.length >> 1;
      while (idx < half) {
        let smallest = (idx << 1) + 1;
        const right = smallest + 1;
        if (right < this.items.length && this.items[right].f < this.items[smallest].f) {
          smallest = right;
        }
        if (this.items[idx].f <= this.items[smallest].f) break;
        const tmp = this.items[idx];
        this.items[idx] = this.items[smallest];
        this.items[smallest] = tmp;
        idx = smallest;
      }
    }
    return top;
  }
}

const NEIGHBORS: ReadonlyArray<[number, number, number]> = [
  [1, 0, 1],
  [-1, 0, 1],
  [0, 1, 1],
  [0, -1, 1],
  [1, 1, Math.SQRT2],
  [1, -1, Math.SQRT2],
  [-1, 1, Math.SQRT2],
  [-1, -1, Math.SQRT2],
];

function floorBucket(y: number): number {
  return Math.round(y / 0.45);
}

function makeNodeKey(ix: number, y: number, iz: number): string {
  return `${ix},${floorBucket(y)},${iz}`;
}

function heuristic3D(x: number, y: number, z: number, gx: number, gy: number, gz: number): number {
  const dx = gx - x;
  const dy = gy - y;
  const dz = gz - z;
  return Math.sqrt(dx * dx + dy * dy + dz * dz);
}

function smoothWaypoints(
  world: BotNavWorld,
  start: NavVec3,
  rawPoints: NavVec3[],
  playerHeight: number,
  clearanceMargin: number
): NavVec3[] {
  if (rawPoints.length <= 1) {
    return rawPoints;
  }
  const smoothed: NavVec3[] = [];
  let anchor = start;
  let idx = 0;
  while (idx < rawPoints.length) {
    let furthest = idx;
    for (let j = rawPoints.length - 1; j > idx; j--) {
      const target = rawPoints[j];
      const seg = world.canTraverseSegment(
        anchor.x,
        anchor.y,
        anchor.z,
        target.x,
        target.z,
        playerHeight,
        clearanceMargin
      );
      if (seg.passable && Math.abs(seg.endY - target.y) <= 0.65) {
        furthest = j;
        break;
      }
    }
    const chosen = rawPoints[furthest];
    smoothed.push(chosen);
    anchor = chosen;
    idx = furthest + 1;
  }
  return smoothed;
}

/**
 * Computes a collision-aware 2.5D waypoint path over XRWorldPhysics & static obstacles.
 */
export function findNavPath(
  world: BotNavWorld,
  start: NavVec3,
  goal: NavVec3,
  opts: BotPathOptions = {}
): BotPathResult {
  const cellSize = opts.cellSize ?? 0.3;
  const playerHeight = opts.playerHeight ?? 1.65;
  const clearanceMargin = opts.clearanceMargin ?? 0.02;
  const goalRadius = Math.max(0, opts.goalRadius ?? 0);
  const maxExpanded = opts.maxExpanded ?? 1600;
  const searchPadding = opts.searchPadding ?? 6.0;

  const startY = world.probeGroundY(start.x, start.y, start.z);
  const startNorm: NavVec3 = { x: start.x, y: startY, z: start.z };
  const goalGroundY = world.probeGroundY(goal.x, goal.y, goal.z);

  const direct = world.canTraverseSegment(
    startNorm.x,
    startNorm.y,
    startNorm.z,
    goal.x,
    goal.z,
    playerHeight,
    clearanceMargin
  );
  if (direct.passable && Math.abs(direct.endY - goalGroundY) <= 0.85) {
    return {
      reachable: true,
      waypoints: [{ x: goal.x, y: direct.endY, z: goal.z }],
    };
  }

  let effGoal: NavVec3 = { x: goal.x, y: goalGroundY, z: goal.z };
  const directDistXZ = Math.hypot(goal.x - startNorm.x, goal.z - startNorm.z);
  if (goalRadius > 0.35 && directDistXZ > goalRadius) {
    const dirToStartX = (startNorm.x - goal.x) / directDistXZ;
    const dirToStartZ = (startNorm.z - goal.z) / directDistXZ;
    const stopX = goal.x + dirToStartX * Math.max(0.45, goalRadius * 0.85);
    const stopZ = goal.z + dirToStartZ * Math.max(0.45, goalRadius * 0.85);
    const stopY = world.probeGroundY(stopX, goalGroundY, stopZ);
    const directStop = world.canTraverseSegment(
      startNorm.x,
      startNorm.y,
      startNorm.z,
      stopX,
      stopZ,
      playerHeight,
      clearanceMargin
    );
    if (
      directStop.passable &&
      Math.abs(directStop.endY - stopY) <= 0.85 &&
      world.canTraverseSegment(stopX, directStop.endY, stopZ, goal.x, goal.z, playerHeight, 0).passable
    ) {
      return {
        reachable: true,
        waypoints: [{ x: stopX, y: directStop.endY, z: stopZ }],
      };
    }
  }

  if (world.isPositionBlocked(effGoal.x, effGoal.y, effGoal.z, playerHeight, clearanceMargin)) {
    const snapped = world.findSafePositionNear(
      goal.x,
      goal.y,
      goal.z,
      startNorm.x - goal.x,
      startNorm.z - goal.z,
      Math.max(0.45, Math.min(goalRadius || 0.65, 1.5)),
      playerHeight
    );
    if (snapped) {
      effGoal = snapped;
    }
  }

  const originX = startNorm.x;
  const originZ = startNorm.z;
  const minX = Math.min(startNorm.x, effGoal.x) - searchPadding;
  const maxX = Math.max(startNorm.x, effGoal.x) + searchPadding;
  const minZ = Math.min(startNorm.z, effGoal.z) - searchPadding;
  const maxZ = Math.max(startNorm.z, effGoal.z) + searchPadding;

  const startBlocked = world.isPositionBlocked(
    startNorm.x,
    startNorm.y,
    startNorm.z,
    playerHeight,
    clearanceMargin
  );

  const open = new MinHeap();
  const bestG = new Map<string, number>();
  const closed = new Set<string>();

  const startNode: SearchNode = {
    key: makeNodeKey(0, startNorm.y, 0),
    ix: 0,
    iz: 0,
    x: startNorm.x,
    y: startNorm.y,
    z: startNorm.z,
    g: 0,
    f: heuristic3D(startNorm.x, startNorm.y, startNorm.z, effGoal.x, effGoal.y, effGoal.z),
    parent: null,
  };
  open.push(startNode);
  bestG.set(startNode.key, 0);

  let expanded = 0;
  let reachedNode: SearchNode | null = null;

  while (open.size > 0 && expanded < maxExpanded) {
    const cur = open.pop()!;
    if (closed.has(cur.key)) continue;
    closed.add(cur.key);
    expanded++;

    const distToEffGoal = Math.hypot(cur.x - effGoal.x, cur.z - effGoal.z);
    if (distToEffGoal <= cellSize * 0.9 && Math.abs(cur.y - effGoal.y) <= 0.65) {
      const tailSeg = world.canTraverseSegment(
        cur.x,
        cur.y,
        cur.z,
        effGoal.x,
        effGoal.z,
        playerHeight,
        clearanceMargin
      );
      if (tailSeg.passable || distToEffGoal <= cellSize * 0.55) {
        reachedNode = cur;
        break;
      }
    }

    if (goalRadius > 0.35) {
      const distToRawGoal = Math.hypot(cur.x - goal.x, cur.z - goal.z);
      if (
        distToRawGoal <= goalRadius * 0.85 &&
        Math.abs(cur.y - goalGroundY) <= 0.65 &&
        world.canTraverseSegment(cur.x, cur.y, cur.z, goal.x, goal.z, playerHeight, 0).passable
      ) {
        reachedNode = cur;
        break;
      }
    }

    const edgeMargin = cur.parent === null && startBlocked ? 0 : clearanceMargin;

    for (const [dix, diz, stepMult] of NEIGHBORS) {
      const nix = cur.ix + dix;
      const niz = cur.iz + diz;
      const nx = originX + nix * cellSize;
      const nz = originZ + niz * cellSize;
      if (nx < minX || nx > maxX || nz < minZ || nz > maxZ) continue;

      const seg = world.canTraverseSegment(cur.x, cur.y, cur.z, nx, nz, playerHeight, edgeMargin);
      if (!seg.passable) continue;

      if (dix !== 0 && diz !== 0) {
        const cx1 = originX + (cur.ix + dix) * cellSize;
        const cz1 = originZ + cur.iz * cellSize;
        const cx2 = originX + cur.ix * cellSize;
        const cz2 = originZ + (cur.iz + diz) * cellSize;
        const c1 = world.canTraverseSegment(cur.x, cur.y, cur.z, cx1, cz1, playerHeight, edgeMargin);
        const c2 = world.canTraverseSegment(cur.x, cur.y, cur.z, cx2, cz2, playerHeight, edgeMargin);
        if (!c1.passable && !c2.passable) continue;
      }

      const nKey = makeNodeKey(nix, seg.endY, niz);
      if (closed.has(nKey)) continue;

      const tentG = cur.g + cellSize * stepMult + Math.abs(seg.endY - cur.y) * 0.25;
      const prevG = bestG.get(nKey);
      if (prevG !== undefined && tentG >= prevG) continue;

      bestG.set(nKey, tentG);
      const h = heuristic3D(nx, seg.endY, nz, effGoal.x, effGoal.y, effGoal.z);
      open.push({
        key: nKey,
        ix: nix,
        iz: niz,
        x: nx,
        y: seg.endY,
        z: nz,
        g: tentG,
        f: tentG + h * 1.15,
        parent: cur,
      });
    }
  }

  if (!reachedNode) {
    return { reachable: false, waypoints: [] };
  }

  const rawPath: NavVec3[] = [];
  let cursor: SearchNode | null = reachedNode;
  while (cursor && cursor.parent !== null) {
    rawPath.push({ x: cursor.x, y: cursor.y, z: cursor.z });
    cursor = cursor.parent;
  }
  rawPath.reverse();

  const lastPt = rawPath[rawPath.length - 1];
  if (
    goalRadius <= 0.35 &&
    (!lastPt || Math.hypot(lastPt.x - effGoal.x, lastPt.z - effGoal.z) > 0.08)
  ) {
    const tailSeg = lastPt
      ? world.canTraverseSegment(lastPt.x, lastPt.y, lastPt.z, effGoal.x, effGoal.z, playerHeight, 0)
      : world.canTraverseSegment(startNorm.x, startNorm.y, startNorm.z, effGoal.x, effGoal.z, playerHeight, 0);
    if (tailSeg.passable) {
      rawPath.push({ x: effGoal.x, y: tailSeg.endY, z: effGoal.z });
    }
  }

  if (rawPath.length === 0) {
    rawPath.push(effGoal);
  }

  const smoothed = smoothWaypoints(world, startNorm, rawPath, playerHeight, clearanceMargin);
  return {
    reachable: true,
    waypoints: smoothed,
  };
}
