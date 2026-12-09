// Package gitstore implements port.KnowledgeStore on Git repositories.
//
// Each org gets a bare repository at <root>/<org-id>.git with one branch,
// main. Documents live at projects/<project>/<path> as Markdown files with a
// YAML front matter block. The hub is the only writer: it builds trees and
// commits directly, so there is no working tree to get out of step.
package gitstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

const (
	branch      = plumbing.Main
	projectsDir = "projects"
)

// Store implements port.KnowledgeStore.
type Store struct {
	root string

	mu    sync.Mutex
	repos map[domain.ID]*orgRepo
}

type orgRepo struct {
	repo *git.Repository
	// commitMu makes Commit's check of the parent and move of the head
	// one step within this process.
	commitMu sync.Mutex
}

// New returns a store keeping repositories under root, creating it if
// needed.
func New(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("create knowledge directory: %w", err)
	}
	return &Store{root: root, repos: map[domain.ID]*orgRepo{}}, nil
}

// RepoPath returns where an org's repository lives on disk.
func (s *Store) RepoPath(orgID domain.ID) string {
	return filepath.Join(s.root, orgID.String()+".git")
}

// open returns the org's repository, creating it on first use.
func (s *Store) open(orgID domain.ID) (*orgRepo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.repos[orgID]; ok {
		return r, nil
	}
	path := s.RepoPath(orgID)
	repo, err := git.PlainOpen(path)
	if errors.Is(err, git.ErrRepositoryNotExists) {
		repo, err = git.PlainInitWithOptions(path, &git.PlainInitOptions{
			Bare:        true,
			InitOptions: git.InitOptions{DefaultBranch: branch},
		})
	}
	if err != nil {
		return nil, fmt.Errorf("open knowledge repository: %w", err)
	}
	r := &orgRepo{repo: repo}
	s.repos[orgID] = r
	return r, nil
}

func (s *Store) Head(_ context.Context, orgID domain.ID) (string, error) {
	r, err := s.open(orgID)
	if err != nil {
		return "", err
	}
	return r.head()
}

func (r *orgRepo) head() (string, error) {
	ref, err := r.repo.Storer.Reference(branch)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read head: %w", err)
	}
	return ref.Hash().String(), nil
}

func (s *Store) Documents(ctx context.Context, orgID domain.ID, revision string) ([]domain.Document, error) {
	if revision == "" {
		return nil, nil
	}
	r, err := s.open(orgID)
	if err != nil {
		return nil, err
	}
	commit, err := r.commit(revision)
	if err != nil {
		return nil, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, fmt.Errorf("read tree of %s: %w", revision, err)
	}
	var docs []domain.Document
	err = tree.Files().ForEach(func(f *object.File) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		project, path, ok := splitRepoPath(f.Name)
		if !ok {
			return nil // not a document; ignore
		}
		content, err := f.Contents()
		if err != nil {
			return fmt.Errorf("read %s: %w", f.Name, err)
		}
		doc, err := decodeDocument(project, path, []byte(content))
		if err != nil {
			return fmt.Errorf("%s at %s: %w", f.Name, revision, err)
		}
		doc.Version = f.Hash.String()
		docs = append(docs, doc)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return docs, nil
}

// commit resolves a revision to a commit, reporting an unknown or malformed
// revision as not found.
func (r *orgRepo) commit(revision string) (*object.Commit, error) {
	if !plumbing.IsHash(revision) {
		return nil, domain.NotFoundf(errmsg.RevisionNotFound, revision)
	}
	c, err := object.GetCommit(r.repo.Storer, plumbing.NewHash(revision))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, domain.NotFoundf(errmsg.RevisionNotFound, revision)
	}
	if err != nil {
		return nil, fmt.Errorf("read revision %s: %w", revision, err)
	}
	return c, nil
}

// splitRepoPath turns projects/<project>/<path> into its parts. Anything
// else, and anything that is not a valid document path, is not a document.
func splitRepoPath(name string) (project, path string, ok bool) {
	rest, ok := strings.CutPrefix(name, projectsDir+"/")
	if !ok {
		return "", "", false
	}
	project, path, ok = strings.Cut(rest, "/")
	if !ok || domain.ValidateSlug(project) != nil || domain.ValidateDocPath(path) != nil {
		return "", "", false
	}
	return project, path, true
}

func repoPath(project, path string) string { return projectsDir + "/" + project + "/" + path }

func (s *Store) Commit(ctx context.Context, orgID domain.ID, c port.KnowledgeChange) (string, error) {
	r, err := s.open(orgID)
	if err != nil {
		return "", err
	}
	r.commitMu.Lock()
	defer r.commitMu.Unlock()

	head, err := r.head()
	if err != nil {
		return "", err
	}
	if head != c.Parent {
		return "", domain.Conflictf(errmsg.KnowledgeChanged, c.Parent)
	}

	// Start from the parent's files, flattened to path -> blob.
	files := map[string]plumbing.Hash{}
	var parents []plumbing.Hash
	if head != "" {
		parent, err := r.commit(head)
		if err != nil {
			return "", err
		}
		tree, err := parent.Tree()
		if err != nil {
			return "", fmt.Errorf("read parent tree: %w", err)
		}
		err = tree.Files().ForEach(func(f *object.File) error {
			files[f.Name] = f.Hash
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("list parent files: %w", err)
		}
		parents = []plumbing.Hash{parent.Hash}
	}

	for _, rm := range c.Remove {
		if err := validateLocation(rm.Project, rm.Path); err != nil {
			return "", err
		}
		name := repoPath(rm.Project, rm.Path)
		if _, ok := files[name]; !ok {
			return "", domain.NotFoundf(errmsg.FileNotFound, name)
		}
		delete(files, name)
	}
	for _, doc := range c.Put {
		if err := validateLocation(doc.Project, doc.Path); err != nil {
			return "", err
		}
		content, err := encodeDocument(doc)
		if err != nil {
			return "", err
		}
		hash, err := r.writeObject(plumbing.BlobObject, content)
		if err != nil {
			return "", err
		}
		files[repoPath(doc.Project, doc.Path)] = hash
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	treeHash, err := r.writeTree(files)
	if err != nil {
		return "", err
	}
	commit := &object.Commit{
		Author:       signature(c.Author, c.At),
		Committer:    signature(c.Committer, c.At),
		Message:      commitMessage(c),
		TreeHash:     treeHash,
		ParentHashes: parents,
	}
	obj := r.repo.Storer.NewEncodedObject()
	if err := commit.Encode(obj); err != nil {
		return "", fmt.Errorf("encode commit: %w", err)
	}
	commitHash, err := r.repo.Storer.SetEncodedObject(obj)
	if err != nil {
		return "", fmt.Errorf("write commit: %w", err)
	}

	newRef := plumbing.NewHashReference(branch, commitHash)
	var oldRef *plumbing.Reference
	if head != "" {
		oldRef = plumbing.NewHashReference(branch, plumbing.NewHash(head))
	}
	if err := r.repo.Storer.CheckAndSetReference(newRef, oldRef); err != nil {
		if errors.Is(err, storage.ErrReferenceHasChanged) {
			return "", domain.Conflictf(errmsg.KnowledgeChanged, c.Parent)
		}
		return "", fmt.Errorf("move head: %w", err)
	}
	return commitHash.String(), nil
}

func validateLocation(project, path string) error {
	if err := domain.ValidateSlug(project); err != nil {
		return err
	}
	return domain.ValidateDocPath(path)
}

func (r *orgRepo) writeObject(t plumbing.ObjectType, content []byte) (plumbing.Hash, error) {
	obj := r.repo.Storer.NewEncodedObject()
	obj.SetType(t)
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("open object: %w", err)
	}
	if _, err := w.Write(content); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("write object: %w", err)
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("close object: %w", err)
	}
	hash, err := r.repo.Storer.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("store object: %w", err)
	}
	return hash, nil
}

// writeTree stores the trees for a flat set of files and returns the root
// tree's hash.
func (r *orgRepo) writeTree(files map[string]plumbing.Hash) (plumbing.Hash, error) {
	type dir struct {
		files map[string]plumbing.Hash
		dirs  map[string]*dir
	}
	newDir := func() *dir { return &dir{files: map[string]plumbing.Hash{}, dirs: map[string]*dir{}} }
	root := newDir()
	for name, hash := range files {
		parts := strings.Split(name, "/")
		d := root
		for _, part := range parts[:len(parts)-1] {
			child, ok := d.dirs[part]
			if !ok {
				child = newDir()
				d.dirs[part] = child
			}
			d = child
		}
		d.files[parts[len(parts)-1]] = hash
	}

	var write func(d *dir) (plumbing.Hash, error)
	write = func(d *dir) (plumbing.Hash, error) {
		tree := &object.Tree{}
		for name, hash := range d.files {
			tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: hash})
		}
		for name, child := range d.dirs {
			hash, err := write(child)
			if err != nil {
				return plumbing.ZeroHash, err
			}
			tree.Entries = append(tree.Entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash})
		}
		// Git orders entries as if directory names ended in '/'.
		key := func(e object.TreeEntry) string {
			if e.Mode == filemode.Dir {
				return e.Name + "/"
			}
			return e.Name
		}
		slices.SortFunc(tree.Entries, func(a, b object.TreeEntry) int { return strings.Compare(key(a), key(b)) })
		obj := r.repo.Storer.NewEncodedObject()
		if err := tree.Encode(obj); err != nil {
			return plumbing.ZeroHash, fmt.Errorf("encode tree: %w", err)
		}
		hash, err := r.repo.Storer.SetEncodedObject(obj)
		if err != nil {
			return plumbing.ZeroHash, fmt.Errorf("store tree: %w", err)
		}
		return hash, nil
	}
	return write(root)
}

func (s *Store) Log(ctx context.Context, orgID domain.ID, since string) ([]domain.KnowledgeCommit, error) {
	r, err := s.open(orgID)
	if err != nil {
		return nil, err
	}
	head, err := r.head()
	if err != nil || head == "" {
		return nil, err
	}
	// History is linear, so following first parents visits every commit.
	var out []domain.KnowledgeCommit
	hash := plumbing.NewHash(head)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if hash.String() == since {
			break
		}
		c, err := object.GetCommit(r.repo.Storer, hash)
		if err != nil {
			return nil, fmt.Errorf("read commit %s: %w", hash, err)
		}
		out = append(out, toKnowledgeCommit(c))
		if len(c.ParentHashes) == 0 {
			break
		}
		hash = c.ParentHashes[0]
	}
	slices.Reverse(out)
	return out, nil
}

// signature is a person as Git records them. Git writes "Name <email>" on
// one header line, so a line break or angle bracket in either would let a
// name forge headers; they are replaced, whatever the caller checked.
func signature(p domain.Person, at time.Time) object.Signature {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f || r == '<' || r == '>' {
				return ' '
			}
			return r
		}, s)
	}
	return object.Signature{Name: clean(p.Name), Email: clean(p.Email), When: at}
}
