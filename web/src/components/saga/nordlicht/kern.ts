import * as THREE from 'three';
import { EffectComposer } from 'three/examples/jsm/postprocessing/EffectComposer.js';
import { OutputPass } from 'three/examples/jsm/postprocessing/OutputPass.js';
import { RenderPass } from 'three/examples/jsm/postprocessing/RenderPass.js';
import { UnrealBloomPass } from 'three/examples/jsm/postprocessing/UnrealBloomPass.js';

/** Waagerechte Lage des Kerns in der Bühne (Anteil der Breite). Die Lichtbahnen starten hier. */
export const KERN_X = 0.27;

/**
 * Der 3D-Kern: ein leuchtender Knoten (das Saga-Zeichen) mit Ringen und Staub.
 * Farbe = Gesundheit (Grün-Quote), Tempo = Last, schub() = ein neuer Push.
 */
export class Kern {
    private renderer: THREE.WebGLRenderer;
    private composer: EffectComposer;
    private bloom: UnrealBloomPass;
    private camera = new THREE.PerspectiveCamera(38, 1, 0.1, 100);
    private scene = new THREE.Scene();
    private knoten: THREE.Mesh;
    private gitter: THREE.Mesh;
    private kugel: THREE.Mesh<THREE.IcosahedronGeometry, THREE.MeshBasicMaterial>;
    private material: THREE.MeshPhysicalMaterial;
    private ringe: THREE.Mesh[] = [];
    private staub: THREE.Points;
    private basis: Float32Array;
    private licht: THREE.PointLight;
    private ziel = new THREE.Color(0x3dffb0);
    private ist = new THREE.Color(0x3dffb0);
    private tempo = 0.18;
    private zielTempo = 0.18;
    private stoss = 0;
    private uhr = new THREE.Clock();
    private raf = 0;
    private ruhig = window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    constructor(private canvas: HTMLCanvasElement) {
        this.renderer = new THREE.WebGLRenderer({ canvas, antialias: true, powerPreference: 'high-performance' });
        this.renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
        this.renderer.setClearColor(0x04130f, 1);
        this.scene.fog = new THREE.FogExp2(0x04130f, 0.045);
        this.camera.position.set(0, 0, 9.5);

        const gruppe = new THREE.Group();
        gruppe.scale.setScalar(0.66);
        this.scene.add(gruppe);

        const geo = new THREE.TorusKnotGeometry(1.05, 0.26, 260, 28, 2, 3);
        this.material = new THREE.MeshPhysicalMaterial({
            color: 0x0a2c25, emissive: 0x3dffb0, emissiveIntensity: 0.12, metalness: 0.7, roughness: 0.18, clearcoat: 1, clearcoatRoughness: 0.15,
        });
        this.knoten = new THREE.Mesh(geo, this.material);
        this.gitter = new THREE.Mesh(geo, new THREE.MeshBasicMaterial({ color: 0x8dffd8, wireframe: true, transparent: true, opacity: 0.07 }));
        this.gitter.scale.setScalar(1.025);
        this.kugel = new THREE.Mesh(new THREE.IcosahedronGeometry(0.3, 4), new THREE.MeshBasicMaterial({ color: 0xbfffe8 }));
        gruppe.add(this.knoten, this.gitter, this.kugel);

        for (const [r, dicke, deckkraft, kipp] of [[2.05, 0.008, 0.55, 0.3], [2.45, 0.005, 0.32, -0.35], [2.9, 0.004, 0.2, 0.15]]) {
            const ring = new THREE.Mesh(
                new THREE.TorusGeometry(r, dicke, 8, 220),
                new THREE.MeshBasicMaterial({ color: 0x4be3ff, transparent: true, opacity: deckkraft }),
            );
            ring.rotation.x = Math.PI / 2 + kipp;
            ring.rotation.y = -kipp * 0.8;
            this.ringe.push(ring);
            gruppe.add(ring);
        }

        const n = 2600;
        this.basis = new Float32Array(n * 3);
        let seed = 7; // fester Zufall: gleiche Wolke bei jedem Laden
        const zufall = () => ((seed = (seed * 16807) % 2147483647) / 2147483647);
        for (let i = 0; i < n; i++) {
            const r = 2.2 + Math.pow(zufall(), 2.2) * 2.6, th = zufall() * Math.PI * 2, ph = Math.acos(2 * zufall() - 1);
            this.basis[i * 3] = r * Math.sin(ph) * Math.cos(th);
            this.basis[i * 3 + 1] = r * Math.cos(ph) * 0.55;
            this.basis[i * 3 + 2] = r * Math.sin(ph) * Math.sin(th);
        }
        const staubGeo = new THREE.BufferGeometry();
        staubGeo.setAttribute('position', new THREE.BufferAttribute(this.basis.slice(), 3));
        this.staub = new THREE.Points(staubGeo, new THREE.PointsMaterial({
            color: 0x9cffdc, size: 0.03, transparent: true, opacity: 0.5, blending: THREE.AdditiveBlending, depthWrite: false,
        }));
        gruppe.add(this.staub);

        this.scene.add(new THREE.AmbientLight(0x2a6b5c, 0.6));
        this.licht = new THREE.PointLight(0x3dffb0, 60, 30);
        this.licht.position.set(3, 2, 4);
        const zweites = new THREE.PointLight(0x4be3ff, 40, 30);
        zweites.position.set(-4, -2, 3);
        this.scene.add(this.licht, zweites);

        this.composer = new EffectComposer(this.renderer);
        this.composer.addPass(new RenderPass(this.scene, this.camera));
        this.bloom = new UnrealBloomPass(new THREE.Vector2(1, 1), 0.55, 0.45, 0.32);
        this.composer.addPass(this.bloom);
        this.composer.addPass(new OutputPass());
        this.bild();
    }

    groesse(w: number, h: number): void {
        if (w < 1 || h < 1) {
            return;
        }
        this.renderer.setSize(w, h, false);
        this.composer.setSize(w, h);
        this.bloom.setSize(w, h);
        this.camera.aspect = w / h;
        this.camera.setViewOffset(w, h, w * (0.5 - KERN_X), 0, w, h); // Kern nach links schieben
        this.camera.updateProjectionMatrix();
    }

    /** Grün-Quote 0..1 färbt den Kern, laufende Jobs beschleunigen ihn. */
    zustand(quote: number, laufend: number): void {
        this.ziel.set(quote > 0.85 ? 0x3dffb0 : quote > 0.6 ? 0xffbd59 : 0xff5d72);
        this.zielTempo = 0.18 + laufend * 0.12;
    }

    schub(): void {
        this.stoss = Math.min(1.5, this.stoss + 0.6);
    }

    private bild = (): void => {
        const dt = Math.min(this.uhr.getDelta(), 0.05), t = this.uhr.elapsedTime;
        this.tempo += (this.zielTempo - this.tempo) * dt * 2;
        this.stoss *= Math.pow(0.12, dt);
        this.ist.lerp(this.ziel, dt * 1.5);
        this.material.emissive.copy(this.ist);
        this.kugel.material.color.copy(this.ist).lerp(new THREE.Color(0xffffff), 0.2);
        this.licht.color.copy(this.ist);
        if (!this.ruhig && !document.hidden) {
            this.knoten.rotation.x += dt * this.tempo * 0.6;
            this.knoten.rotation.y += dt * this.tempo;
            this.gitter.rotation.copy(this.knoten.rotation);
            this.ringe.forEach((ring, i) => {
                ring.rotation.z += dt * (0.12 + i * 0.07) * (i % 2 ? -1 : 1) * (1 + this.stoss);
            });
            this.staub.rotation.y += dt * 0.04 * (1 + this.stoss * 3);
            const pos = this.staub.geometry.attributes.position as THREE.BufferAttribute;
            const a = pos.array as Float32Array, k = 1 + this.stoss * 0.35;
            for (let i = 0; i < a.length; i += 3) {
                const w = 1 + Math.sin(t * 0.8 + i * 0.013) * 0.015;
                a[i] = this.basis[i] * k * w;
                a[i + 1] = this.basis[i + 1] * k * w;
                a[i + 2] = this.basis[i + 2] * k * w;
            }
            pos.needsUpdate = true;
            this.kugel.scale.setScalar(1 + Math.sin(t * 2.2) * 0.04 + this.stoss * 0.35);
        }
        this.bloom.strength = 0.55 + this.stoss * 0.5;
        if (!document.hidden) {
            this.composer.render();
        }
        this.raf = requestAnimationFrame(this.bild);
    };

    entsorgen(): void {
        cancelAnimationFrame(this.raf);
        this.scene.traverse((o) => {
            const m = o as THREE.Mesh;
            m.geometry?.dispose();
            const mats = Array.isArray(m.material) ? m.material : m.material ? [m.material] : [];
            mats.forEach((x) => x.dispose());
        });
        this.composer.dispose();
        this.renderer.dispose();
    }
}
