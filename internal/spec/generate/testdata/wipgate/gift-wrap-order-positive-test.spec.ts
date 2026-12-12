import { test, forChannels, ChannelType } from './base/fixtures.js';
import { criteria } from '../../commons/criteria.js';

forChannels(ChannelType.UI, ChannelType.API)(() => {
    test('shouldMarkOrderAsGiftWrapped', criteria('UC-001.1'), async ({ scenario }) => {
        test.skip(process.env.GH_OPTIVEM_RUN_WIP_TESTS !== '1', 'Work-in-progress test; set GH_OPTIVEM_RUN_WIP_TESTS=1 to run');

        await scenario
            .when()
            .placeOrder()
            .withGiftWrap()
            .then()
            .shouldSucceed();
    });

    test('shouldPlaceOrder', criteria('UC-001.2'), async ({ scenario }) => {
        await scenario
            .when()
            .placeOrder()
            .then()
            .shouldSucceed();
    });
});
