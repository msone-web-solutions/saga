// WebAuthn im Browser: Optionen vom Server (JSON mit base64url) in ArrayBuffer umwandeln und zurück.

const zuPuffer = (s: string): ArrayBuffer => {
    const b64 = s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4);
    const bin = atob(b64);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);

    return out.buffer;
};

const zuText = (b: ArrayBuffer | null | undefined): string | undefined => {
    if (!b) return undefined;
    let s = '';
    new Uint8Array(b).forEach((x) => (s += String.fromCharCode(x)));

    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
};

type Roh = Record<string, unknown> & { publicKey: Record<string, unknown> };

export const passkeysMoeglich = () => typeof window !== 'undefined' && 'PublicKeyCredential' in window;

export async function passkeyErstellen(optionen: Roh): Promise<unknown> {
    const pk = { ...optionen.publicKey } as Record<string, any>;
    pk.challenge = zuPuffer(pk.challenge);
    pk.user = { ...pk.user, id: zuPuffer(pk.user.id) };
    pk.excludeCredentials = (pk.excludeCredentials ?? []).map((c: any) => ({ ...c, id: zuPuffer(c.id) }));
    const cred = (await navigator.credentials.create({ publicKey: pk as PublicKeyCredentialCreationOptions })) as PublicKeyCredential;
    const a = cred.response as AuthenticatorAttestationResponse;

    return {
        id: cred.id,
        rawId: zuText(cred.rawId),
        type: cred.type,
        response: {
            clientDataJSON: zuText(a.clientDataJSON),
            attestationObject: zuText(a.attestationObject),
            transports: a.getTransports?.() ?? [],
        },
        clientExtensionResults: cred.getClientExtensionResults(),
    };
}

export async function passkeyPruefen(optionen: Roh): Promise<unknown> {
    const pk = { ...optionen.publicKey } as Record<string, any>;
    pk.challenge = zuPuffer(pk.challenge);
    pk.allowCredentials = (pk.allowCredentials ?? []).map((c: any) => ({ ...c, id: zuPuffer(c.id) }));
    const cred = (await navigator.credentials.get({ publicKey: pk as PublicKeyCredentialRequestOptions })) as PublicKeyCredential;
    const a = cred.response as AuthenticatorAssertionResponse;

    return {
        id: cred.id,
        rawId: zuText(cred.rawId),
        type: cred.type,
        response: {
            clientDataJSON: zuText(a.clientDataJSON),
            authenticatorData: zuText(a.authenticatorData),
            signature: zuText(a.signature),
            userHandle: zuText(a.userHandle),
        },
        clientExtensionResults: cred.getClientExtensionResults(),
    };
}
