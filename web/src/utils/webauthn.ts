/**
 * WebAuthn / Passkey Base64URL 编解码与浏览器协议封装
 */

export function base64urlToBuffer(base64url: string): ArrayBuffer {
  const pad = '='.repeat((4 - (base64url.length % 4)) % 4);
  const base64 = (base64url + pad).replace(/-/g, '+').replace(/_/g, '/');
  const bin = atob(base64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return bytes.buffer;
}

export function bufferToBase64url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let bin = '';
  for (let i = 0; i < bytes.byteLength; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function isWebAuthnSupported(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.PublicKeyCredential !== 'undefined' &&
    typeof navigator.credentials !== 'undefined'
  );
}

/** 将后端返回的 CreationOptions 转换为 navigator.credentials.create 所需结构 */
export function prepareCreationOptions(raw: any): CredentialCreationOptions {
  const pk = raw?.publicKey ?? raw;
  return {
    publicKey: {
      ...pk,
      challenge: base64urlToBuffer(pk.challenge),
      user: {
        ...pk.user,
        id: base64urlToBuffer(pk.user.id),
      },
      excludeCredentials: (pk.excludeCredentials || []).map((c: any) => ({
        ...c,
        id: base64urlToBuffer(c.id),
      })),
    },
  };
}

/** 将 navigator.credentials.create 返回的凭据序列化为后端 go-webauthn 可解析的 JSON */
export function serializeAttestationCredential(cred: PublicKeyCredential) {
  const resp = cred.response as AuthenticatorAttestationResponse;
  return {
    id: cred.id,
    rawId: bufferToBase64url(cred.rawId),
    type: cred.type,
    response: {
      attestationObject: bufferToBase64url(resp.attestationObject),
      clientDataJSON: bufferToBase64url(resp.clientDataJSON),
      transports: typeof resp.getTransports === 'function' ? resp.getTransports() : undefined,
    },
  };
}

/** 将后端返回的 RequestOptions 转换为 navigator.credentials.get 所需结构 */
export function prepareRequestOptions(raw: any): CredentialRequestOptions {
  const pk = raw?.publicKey ?? raw;
  return {
    publicKey: {
      ...pk,
      challenge: base64urlToBuffer(pk.challenge),
      allowCredentials: (pk.allowCredentials || []).map((c: any) => ({
        ...c,
        id: base64urlToBuffer(c.id),
      })),
    },
  };
}

/** 将 navigator.credentials.get 返回的断言序列化为后端 go-webauthn 可解析的 JSON */
export function serializeAssertionCredential(cred: PublicKeyCredential) {
  const resp = cred.response as AuthenticatorAssertionResponse;
  return {
    id: cred.id,
    rawId: bufferToBase64url(cred.rawId),
    type: cred.type,
    response: {
      authenticatorData: bufferToBase64url(resp.authenticatorData),
      clientDataJSON: bufferToBase64url(resp.clientDataJSON),
      signature: bufferToBase64url(resp.signature),
      userHandle: resp.userHandle ? bufferToBase64url(resp.userHandle) : null,
    },
  };
}
