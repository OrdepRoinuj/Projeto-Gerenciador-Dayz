import type { Enrollment as E } from "../api";

/** Segredo TOTP recem-criado: mostrado uma unica vez. */
export function EnrollmentCard({ enr, who }: { enr: E; who: string }) {
  return (
    <div className="card enroll" role="status">
      <h2>TOTP de {who}</h2>
      <p>Escaneie no app autenticador agora. O segredo não é mostrado de novo.</p>
      <div className="enroll-body">
        {enr.qr_png && <img src={enr.qr_png} alt={`QR code do TOTP de ${who}`} width={180} height={180} />}
        <div>
          <div className="small muted">Segredo (digitação manual)</div>
          <code className="secret">{enr.secret}</code>
        </div>
      </div>
    </div>
  );
}