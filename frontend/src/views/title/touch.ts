import { css } from 'lit';

// Small pills are 36px on a desktop pointer; on a phone every target is 44px.
export const touch = css`
    @media (max-width: 899px) {
        .btn.sm { min-height: 44px; }
    }
`;
