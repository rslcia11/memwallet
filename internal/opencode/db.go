// db.go — acceso de SOLO LECTURA a opencode.db (ADR-0016): memwallet nunca
// escribe en la base de otro programa. OpenCode persiste sesiones/mensajes
// en SQLite propio (Drizzle ORM) con los tokens YA desagregados
// (input=remanente no cacheado, cache.read, cache.write, reasoning como
// subconjunto de observabilidad de output) — verificado empíricamente
// contra la base real del founder antes de escribir este archivo.
package opencode

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	// Mismo driver que internal/store (ADR-0002): puro Go, sin CGo.
	_ "modernc.org/sqlite"
)

const driverName = "sqlite"

// DB es una conexión de solo lectura a opencode.db.
type DB struct {
	db *sql.DB
}

// OpenReadOnly abre opencode.db en modo mode=ro (nativo de SQLite, no una
// convención del driver): a diferencia de store.Open, NUNCA crea el
// archivo. El llamador debe verificar que el path exista antes (el scanner
// lo hace vía os.Stat, para poder distinguir "OpenCode nunca se instaló"
// de un error real sin parsear el texto del error del driver).
func OpenReadOnly(path string) (*DB, error) {
	db, err := sql.Open(driverName, readOnlyDSN(path))
	if err != nil {
		return nil, fmt.Errorf("opencode: open %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("opencode: ping %s: %w", path, err)
	}
	return &DB{db: db}, nil
}

// readOnlyDSN arma la file: URI con mode=ro (mismo criterio de path que
// store.dsn: Windows y Unix indistinguibles para el driver).
func readOnlyDSN(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	u.RawQuery = "mode=ro&_pragma=busy_timeout(5000)"
	return u.String()
}

// Close cierra la conexión.
func (d *DB) Close() error { return d.db.Close() }

// sessionRow es una fila cruda de `session` (columnas mínimas del probe
// barato: id + directory para el cwd, time_updated para el umbral de
// actividad — mismo criterio D2 que internal/claude/scanner.go).
type sessionRow struct {
	ID          string
	Directory   string
	TimeUpdated time.Time
}

// Sessions lista las sesiones de opencode.db, las más viejas primero
// (mismo criterio que el scanner de Claude Code: procesar lo más quieto
// antes). time_updated en la tabla es epoch-millis (convención Drizzle).
func (d *DB) Sessions(ctx context.Context) ([]sessionRow, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, directory, time_updated FROM session ORDER BY time_updated ASC`)
	if err != nil {
		return nil, fmt.Errorf("opencode: query session: %w", err)
	}
	defer rows.Close()

	var out []sessionRow
	for rows.Next() {
		var (
			id, dir string
			updated int64
		)
		if err := rows.Scan(&id, &dir, &updated); err != nil {
			return nil, fmt.Errorf("opencode: scan session: %w", err)
		}
		out = append(out, sessionRow{ID: id, Directory: dir, TimeUpdated: time.UnixMilli(updated).UTC()})
	}
	return out, rows.Err()
}

// ocTokens es la forma de message.data.tokens (verificado empíricamente,
// ADR-0016): Input es el REMANENTE no cacheado (mismo gotcha Q2 que la API
// de Anthropic, internal/wallet/normalize.go); Cache.Read/Write ya vienen
// desagregados; Reasoning es un subconjunto de Output para observabilidad
// — NUNCA se suma (mismo criterio verificado en el shim, ADR-0007 addendum:
// sumarlo duplica el costo, bug #17566 de opencode v1).
type ocTokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	Reasoning int `json:"reasoning"`
	Cache     struct {
		Read  int `json:"read"`
		Write int `json:"write"`
	} `json:"cache"`
}

// ocMessageData es el JSON de message.data para un mensaje assistant
// (solo los campos que consume el sync; el resto del blob se ignora).
type ocMessageData struct {
	Role    string   `json:"role"`
	ModelID string   `json:"modelID"`
	Tokens  ocTokens `json:"tokens"`
	Time    struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
}

// Turn es un turno assistant contabilizable (homólogo de claude.Turn):
// usage crudo tal como lo persiste opencode.db, sin normalizar todavía (la
// normalización vive en el syncer, mismo criterio que internal/claude).
type Turn struct {
	MessageID string
	Model     string
	Timestamp time.Time
	Tokens    ocTokens
}

// AssistantTurns devuelve los turnos assistant COMPLETADOS de una sesión
// (time.completed != 0), en el orden en que opencode los escribió.
// Descarta mensajes sin completar (streaming en curso, o abortados —
// MessageAbortedError trae tokens en cero: el syncer los filtra por
// Input+Output<=0) y filas con JSON inesperado: opencode.db es la base de
// OTRO programa, sin garantía de esquema estable entre versiones, así que
// una fila que no matchea el shape esperado se ignora en vez de romper
// todo el scan (best-effort, mismo espíritu que R4).
func (d *DB) AssistantTurns(ctx context.Context, sessionID string) ([]Turn, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, data FROM message WHERE session_id = ? ORDER BY time_created ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("opencode: query message: %w", err)
	}
	defer rows.Close()

	var turns []Turn
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, fmt.Errorf("opencode: scan message: %w", err)
		}
		var md ocMessageData
		if err := json.Unmarshal([]byte(raw), &md); err != nil {
			continue // fila corrupta/esquema inesperado: se ignora
		}
		if md.Role != "assistant" || md.Time.Completed == 0 {
			continue // no assistant, o mensaje sin terminar
		}
		turns = append(turns, Turn{
			MessageID: id,
			Model:     md.ModelID,
			Timestamp: time.UnixMilli(md.Time.Completed).UTC(),
			Tokens:    md.Tokens,
		})
	}
	return turns, rows.Err()
}
