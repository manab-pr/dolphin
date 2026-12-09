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
	"maps"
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

// Purge implements port.KnowledgeStore. The hub writes only loose objects
// and one branch, so once the branch points at the rewritten history,
// everything the old one alone held can be found and deleted.
func (s *Store) Purge(ctx context.Context, orgID domain.ID, project string) (string, error) {
	if err := domain.ValidateSlug(project); err != nil {
		return "", err
	}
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
	newHead, err := r.withoutProject(ctx, head, project)
	if err != nil {
		return "", err
	}
	if newHead != head {
		old := plumbing.NewHashReference(branch, plumbing.NewHash(head))
		if newHead == "" {
			err = r.repo.Storer.RemoveReference(branch)
		} else {
			err = r.repo.Storer.CheckAndSetReference(plumbing.NewHashReference(branch, plumbing.NewHash(newHead)), old)
		}
		if err != nil {
			return "", fmt.Errorf("move head: %w", err)
		}
	}
	// Always, so that purging again finishes a purge that stopped here.
	if err := r.repo.Prune(git.PruneOptions{Handler: r.repo.DeleteObject}); err != nil {
		return "", fmt.Errorf("remove the old history: %w", err)
	}
	// Open the repository afresh next time: this one remembers objects
	// that are gone.
	s.mu.Lock()
	delete(s.repos, orgID)
	s.mu.Unlock()
	return newHead, nil
}

// withoutProject writes the history up to head again without the project's
// documents and returns its new head: head itself if the history never held
// one, "" if nothing is left.
func (r *orgRepo) withoutProject(ctx context.Context, head, project string) (string, error) {
	if head == "" {
		return "", nil
	}
	// History is linear: collect it, then go through it oldest first.
	var commits []*object.Commit
	for hash := plumbing.NewHash(head); ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		c, err := object.GetCommit(r.repo.Storer, hash)
		if err != nil {
			return "", fmt.Errorf("read commit %s: %w", hash, err)
		}
		commits = append(commits, c)
		if len(c.ParentHashes) == 0 {
			break
		}
		hash = c.ParentHashes[0]
	}
	slices.Reverse(commits)

	prefix := repoPath(project, "")
	var (
		// before and kept are the files of the previous commit, as they
		// were and without the project's.
		before  = map[string]plumbing.Hash{}
		kept    = map[string]plumbing.Hash{}
		newHead plumbing.Hash
		// rewriting is set from the first commit that has to change.
		rewriting bool
	)
	for _, c := range commits {
		tree, err := c.Tree()
		if err != nil {
			return "", fmt.Errorf("read tree of %s: %w", c.Hash, err)
		}
		all, files := map[string]plumbing.Hash{}, map[string]plumbing.Hash{}
		err = tree.Files().ForEach(func(f *object.File) error {
			all[f.Name] = f.Hash
			if !strings.HasPrefix(f.Name, prefix) {
				files[f.Name] = f.Hash
			}
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("list files of %s: %w", c.Hash, err)
		}
		// A commit that changed only the project's documents is dropped
		// whole: its message names them and says why.
		aboutProjectOnly := maps.Equal(files, kept) && !maps.Equal(all, before)
		before, kept = all, files
		if !rewriting && len(all) == len(files) {
			newHead = c.Hash // nothing of the project yet: the commit stays as it is
			continue
		}
		rewriting = true
		if aboutProjectOnly {
			continue
		}
		treeHash, err := r.writeTree(files)
		if err != nil {
			return "", err
		}
		commit := &object.Commit{
			Author: c.Author, Committer: c.Committer, Message: c.Message, Encoding: c.Encoding, TreeHash: treeHash,
		}
		if !newHead.IsZero() {
			commit.ParentHashes = []plumbing.Hash{newHead}
		}
		obj := r.repo.Storer.NewEncodedObject()
		if err := commit.Encode(obj); err != nil {
			return "", fmt.Errorf("encode commit: %w", err)
		}
		if newHead, err = r.repo.Storer.SetEncodedObject(obj); err != nil {
			return "", fmt.Errorf("write commit: %w", err)
		}
	}
	if newHead.IsZero() {
		return "", nil
	}
	return newHead.String(), nil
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
