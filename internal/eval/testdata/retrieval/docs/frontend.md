# Frontend

## Components

Build screens from the design system's components; do not restyle them
locally. New components go through design review.

## State

Server state lives in the query cache; component state stays local. Do not
add a global store for data the server owns.

## Accessibility

Every interactive element is reachable by keyboard and has a label. Check
colour contrast against WCAG AA.
