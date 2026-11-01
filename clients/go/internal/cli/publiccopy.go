package cli

import (
	"errors"

	"daisugi-verify/internal/pathways"
)

// publicCopy is active_public_copy: the copy of p that may leave the box,
// embedded with the active matcher. A matcher this binary does not carry
// is a description that cannot be embedded: refused.
func (e *Env) publicCopy(p *pathways.Pathway) (*pathways.Pathway, error) {
	m, notBuilt, err := e.matcher()
	if err == nil && m == nil {
		err = errors.New("matcher_model=" + notBuilt + " is not a built embedder")
	}
	if err != nil {
		return nil, &pathways.NotPublicError{Msg: "cannot embed the public description: " + err.Error()}
	}
	emb, err := m.Embedder()
	if err != nil {
		return nil, &pathways.NotPublicError{Msg: "cannot embed the public description: " + err.Error()}
	}
	return pathways.PublicCopy(p, func(text string) ([]float64, error) { return emb.Encode(text), nil }, m.Identity)
}

// notPublic reports a pathway that cannot leave the box, as the Python
// commands do: "error: <why>" and exit 1.
func (e *Env) notPublic(err error) error {
	var np *pathways.NotPublicError
	if !errors.As(err, &np) {
		return err
	}
	e.errf("error: %s\n", np.Msg)
	return exit(1)
}
