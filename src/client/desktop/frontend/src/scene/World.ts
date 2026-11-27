import * as THREE from "three";
import { PlayerState, Transform } from "../bridge/protocol";

interface RemoteAvatar {
  playerId: number;
  name: string;
  root: THREE.Group;
  targetPos: THREE.Vector3;
  targetQuat: THREE.Quaternion;
}

const ACCENT_PALETTE = [0x4f8cff, 0xff6b81, 0x2ed573, 0xffa502, 0xa55eea, 0x1e90ff, 0x00d2d3];

function createNameTag(text: string): THREE.Sprite {
  const canvas = document.createElement("canvas");
  canvas.width = 256;
  canvas.height = 64;
  const ctx = canvas.getContext("2d")!;
  ctx.fillStyle = "rgba(15, 20, 32, 0.78)";
  ctx.beginPath();
  ctx.roundRect(12, 12, 232, 40, 12);
  ctx.fill();
  ctx.strokeStyle = "rgba(255,255,255,0.22)";
  ctx.lineWidth = 2;
  ctx.stroke();

  ctx.fillStyle = "#ffffff";
  ctx.font = "bold 22px 'Segoe UI', 'Microsoft YaHei', sans-serif";
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(text.slice(0, 16), 128, 33);

  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  const mat = new THREE.SpriteMaterial({ map: tex, transparent: true, depthTest: false });
  const sprite = new THREE.Sprite(mat);
  sprite.scale.set(1.6, 0.4, 1);
  sprite.position.set(0, 2.05, 0);
  return sprite;
}

function createPlaceholderAvatar(name: string, colorHex: number): THREE.Group {
  const group = new THREE.Group();

  const bodyMat = new THREE.MeshStandardMaterial({
    color: colorHex,
    roughness: 0.45,
    metalness: 0.1,
  });
  const body = new THREE.Mesh(new THREE.CapsuleGeometry(0.28, 0.72, 8, 16), bodyMat);
  body.position.y = 0.72;
  body.castShadow = true;
  group.add(body);

  const headMat = new THREE.MeshStandardMaterial({
    color: 0xf0f4f8,
    roughness: 0.35,
  });
  const head = new THREE.Mesh(new THREE.SphereGeometry(0.22, 18, 18), headMat);
  head.position.y = 1.48;
  head.castShadow = true;
  group.add(head);

  // Visor indicating forward (-Z in Three.js standard facing, or +Z; we face -Z? Let's face +Z for VRM 1.0!)
  // VRM 1.0 characters face +Z in right-handed Y-up space.
  const visorMat = new THREE.MeshStandardMaterial({
    color: 0x162033,
    emissive: colorHex,
    emissiveIntensity: 0.35,
    roughness: 0.2,
  });
  const visor = new THREE.Mesh(new THREE.BoxGeometry(0.26, 0.09, 0.08), visorMat);
  visor.position.set(0, 1.5, 0.19);
  group.add(visor);

  group.add(createNameTag(name));
  return group;
}

export class World {
  private container: HTMLElement;
  private scene: THREE.Scene;
  private camera: THREE.PerspectiveCamera;
  private renderer: THREE.WebGLRenderer;
  private clock = new THREE.Clock();

  private localRoot: THREE.Group | null = null;
  private localPos = new THREE.Vector3(0, 0, 0);
  private localVelY = 0;
  private localQuat = new THREE.Quaternion();
  private remotes = new Map<number, RemoteAvatar>();

  // Third-person camera orbit state
  private camYaw = 0;
  private camPitch = 0.32;
  private camDist = 4.6;
  private isDragging = false;
  private lastMouseX = 0;
  private lastMouseY = 0;

  private keys = new Set<string>();
  private inputEnabled = false;
  private syncAccumulator = 0;
  private onLocalTransform?: (tf: Transform) => void;
  private onCoordsUpdate?: (pos: THREE.Vector3) => void;

  constructor(
    container: HTMLElement,
    opts: {
      onLocalTransform?: (tf: Transform) => void;
      onCoordsUpdate?: (pos: THREE.Vector3) => void;
    }
  ) {
    this.container = container;
    this.onLocalTransform = opts.onLocalTransform;
    this.onCoordsUpdate = opts.onCoordsUpdate;

    this.scene = new THREE.Scene();
    this.scene.background = new THREE.Color(0x111722);
    this.scene.fog = new THREE.Fog(0x111722, 24, 75);

    this.camera = new THREE.PerspectiveCamera(
      60,
      container.clientWidth / Math.max(1, container.clientHeight),
      0.1,
      200
    );

    this.renderer = new THREE.WebGLRenderer({ antialias: true });
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    this.renderer.setSize(container.clientWidth, container.clientHeight);
    this.renderer.shadowMap.enabled = true;
    this.renderer.shadowMap.type = THREE.PCFSoftShadowMap;
    container.appendChild(this.renderer.domElement);

    this.buildEnvironment();
    this.bindEvents();
    this.animate();
  }

  private buildEnvironment(): void {
    const hemi = new THREE.HemisphereLight(0xcfe0ff, 0x263248, 0.9);
    this.scene.add(hemi);

    const sun = new THREE.DirectionalLight(0xffffff, 1.35);
    sun.position.set(12, 20, 10);
    sun.castShadow = true;
    sun.shadow.mapSize.set(1024, 1024);
    sun.shadow.camera.near = 1;
    sun.shadow.camera.far = 60;
    const d = 18;
    sun.shadow.camera.left = -d;
    sun.shadow.camera.right = d;
    sun.shadow.camera.top = d;
    sun.shadow.camera.bottom = -d;
    this.scene.add(sun);

    const floor = new THREE.Mesh(
      new THREE.PlaneGeometry(120, 120),
      new THREE.MeshStandardMaterial({ color: 0x1a2232, roughness: 0.9 })
    );
    floor.rotation.x = -Math.PI / 2;
    floor.receiveShadow = true;
    this.scene.add(floor);

    const grid = new THREE.GridHelper(100, 100, 0x3b63a8, 0x24314a);
    grid.position.y = 0.004;
    this.scene.add(grid);

    // Subtle spatial landmarks around Lobby 0 center
    const pillarMat = new THREE.MeshStandardMaterial({ color: 0x2b3a55, roughness: 0.6 });
    const ringPoints: [number, number][] = [
      [8, 8],
      [-8, 8],
      [8, -8],
      [-8, -8],
    ];
    for (const [x, z] of ringPoints) {
      const pillar = new THREE.Mesh(new THREE.CylinderGeometry(0.45, 0.55, 3.2, 12), pillarMat);
      pillar.position.set(x, 1.6, z);
      pillar.castShadow = true;
      pillar.receiveShadow = true;
      this.scene.add(pillar);
    }
  }

  public setSessionActive(active: boolean, localName?: string, localPlayerId?: number): void {
    this.inputEnabled = active;
    if (this.localRoot) {
      this.scene.remove(this.localRoot);
      this.localRoot = null;
    }
    this.clearRemotePlayers();

    if (active && localName) {
      const color = ACCENT_PALETTE[(localPlayerId ?? 0) % ACCENT_PALETTE.length];
      this.localRoot = createPlaceholderAvatar(localName, color);
      // Spawn slightly offset by playerId so two clients don't overlap identically.
      const angle = ((localPlayerId ?? 1) * 1.7) % (Math.PI * 2);
      this.localPos.set(Math.cos(angle) * 2.2, 0, Math.sin(angle) * 2.2);
      this.localVelY = 0;
      this.localQuat.identity();
      this.localRoot.position.copy(this.localPos);
      this.scene.add(this.localRoot);
    }
  }

  public upsertRemotePlayer(p: PlayerState): void {
    let remote = this.remotes.get(p.playerId);
    if (!remote) {
      const color = ACCENT_PALETTE[p.playerId % ACCENT_PALETTE.length];
      const root = createPlaceholderAvatar(p.name, color);
      root.position.set(p.transform.pos[0], p.transform.pos[1], p.transform.pos[2]);
      root.quaternion.set(p.transform.rot[0], p.transform.rot[1], p.transform.rot[2], p.transform.rot[3]);
      this.scene.add(root);
      remote = {
        playerId: p.playerId,
        name: p.name,
        root,
        targetPos: root.position.clone(),
        targetQuat: root.quaternion.clone(),
      };
      this.remotes.set(p.playerId, remote);
    }
  }

  public removeRemotePlayer(playerId: number): void {
    const remote = this.remotes.get(playerId);
    if (remote) {
      this.scene.remove(remote.root);
      this.remotes.delete(playerId);
    }
  }

  public applyRemoteTransform(playerId: number, tf: Transform): void {
    const remote = this.remotes.get(playerId);
    if (!remote) return;
    remote.targetPos.set(tf.pos[0], tf.pos[1], tf.pos[2]);
    remote.targetQuat.set(tf.rot[0], tf.rot[1], tf.rot[2], tf.rot[3]).normalize();
  }

  public clearRemotePlayers(): void {
    for (const remote of this.remotes.values()) {
      this.scene.remove(remote.root);
    }
    this.remotes.clear();
  }

  public getRemoteCount(): number {
    return this.remotes.size;
  }

  private bindEvents(): void {
    window.addEventListener("resize", () => {
      const w = this.container.clientWidth;
      const h = Math.max(1, this.container.clientHeight);
      this.camera.aspect = w / h;
      this.camera.updateProjectionMatrix();
      this.renderer.setSize(w, h);
    });

    window.addEventListener("keydown", (e) => {
      if (this.isTypingInInput()) return;
      this.keys.add(e.code);
    });
    window.addEventListener("keyup", (e) => {
      this.keys.delete(e.code);
    });
    window.addEventListener("blur", () => this.keys.clear());

    const dom = this.renderer.domElement;
    dom.addEventListener("contextmenu", (e) => e.preventDefault());
    dom.addEventListener("mousedown", (e) => {
      if (!this.inputEnabled) return;
      this.isDragging = true;
      this.lastMouseX = e.clientX;
      this.lastMouseY = e.clientY;
    });
    window.addEventListener("mouseup", () => {
      this.isDragging = false;
    });
    window.addEventListener("mousemove", (e) => {
      if (!this.isDragging) return;
      const dx = e.clientX - this.lastMouseX;
      const dy = e.clientY - this.lastMouseY;
      this.lastMouseX = e.clientX;
      this.lastMouseY = e.clientY;
      this.camYaw -= dx * 0.006;
      this.camPitch = THREE.MathUtils.clamp(this.camPitch + dy * 0.005, -0.25, 1.25);
    });
    dom.addEventListener(
      "wheel",
      (e) => {
        if (!this.inputEnabled) return;
        this.camDist = THREE.MathUtils.clamp(this.camDist + e.deltaY * 0.004, 2.0, 12.0);
      },
      { passive: true }
    );
  }

  private isTypingInInput(): boolean {
    const el = document.activeElement;
    return el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement;
  }

  private animate = (): void => {
    requestAnimationFrame(this.animate);
    const dt = Math.min(this.clock.getDelta(), 0.05);

    if (this.inputEnabled && this.localRoot) {
      this.updateLocalPlayer(dt);
      this.updateCamera();

      // Send local Transform at ~25Hz
      this.syncAccumulator += dt;
      if (this.syncAccumulator >= 0.04) {
        this.syncAccumulator = 0;
        this.onLocalTransform?.({
          pos: [this.localPos.x, this.localPos.y, this.localPos.z],
          rot: [this.localQuat.x, this.localQuat.y, this.localQuat.z, this.localQuat.w],
        });
      }
    } else {
      // Idle scenic orbit behind login overlay
      const t = this.clock.elapsedTime * 0.15;
      this.camera.position.set(Math.sin(t) * 10, 5.5, Math.cos(t) * 10);
      this.camera.lookAt(0, 1.2, 0);
    }

    // Smoothly interpolate all remote players
    const alpha = 1 - Math.exp(-14 * dt);
    for (const remote of this.remotes.values()) {
      remote.root.position.lerp(remote.targetPos, alpha);
      remote.root.quaternion.slerp(remote.targetQuat, alpha);
    }

    this.renderer.render(this.scene, this.camera);
  };

  private updateLocalPlayer(dt: number): void {
    let moveX = 0;
    let moveZ = 0;
    if (this.keys.has("KeyW") || this.keys.has("ArrowUp")) moveZ += 1;
    if (this.keys.has("KeyS") || this.keys.has("ArrowDown")) moveZ -= 1;
    if (this.keys.has("KeyA") || this.keys.has("ArrowLeft")) moveX -= 1;
    if (this.keys.has("KeyD") || this.keys.has("ArrowRight")) moveX += 1;

    const speed = this.keys.has("ShiftLeft") || this.keys.has("ShiftRight") ? 6.8 : 3.8;

    if (moveX !== 0 || moveZ !== 0) {
      // Forward vector projected on XZ plane based on camera yaw
      const forward = new THREE.Vector3(-Math.sin(this.camYaw), 0, -Math.cos(this.camYaw));
      const right = new THREE.Vector3(Math.cos(this.camYaw), 0, -Math.sin(this.camYaw));
      const dir = new THREE.Vector3()
        .addScaledVector(forward, moveZ)
        .addScaledVector(right, moveX)
        .normalize();

      this.localPos.addScaledVector(dir, speed * dt);

      // Character faces movement direction (+Z forward convention for VRM 1.0)
      const targetYaw = Math.atan2(dir.x, dir.z);
      const targetQuat = new THREE.Quaternion().setFromAxisAngle(new THREE.Vector3(0, 1, 0), targetYaw);
      this.localQuat.slerp(targetQuat, 1 - Math.exp(-14 * dt));
    }

    // Jump & gravity
    if (this.keys.has("Space") && this.localPos.y <= 0.001) {
      this.localVelY = 6.2;
    }
    this.localVelY -= 18.0 * dt;
    this.localPos.y += this.localVelY * dt;
    if (this.localPos.y < 0) {
      this.localPos.y = 0;
      this.localVelY = 0;
    }

    this.localRoot!.position.copy(this.localPos);
    this.localRoot!.quaternion.copy(this.localQuat);
    this.onCoordsUpdate?.(this.localPos);
  }

  private updateCamera(): void {
    const target = new THREE.Vector3(this.localPos.x, this.localPos.y + 1.35, this.localPos.z);
    const horiz = Math.cos(this.camPitch) * this.camDist;
    const vert = Math.sin(this.camPitch) * this.camDist;
    this.camera.position.set(
      target.x + Math.sin(this.camYaw) * horiz,
      target.y + vert,
      target.z + Math.cos(this.camYaw) * horiz
    );
    this.camera.lookAt(target);
  }
}
