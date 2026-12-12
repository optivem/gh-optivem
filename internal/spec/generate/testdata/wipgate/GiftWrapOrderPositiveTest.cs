using Optivem.Testing;

namespace SystemTests.Latest.AcceptanceTests;

public class GiftWrapOrderPositiveTest : BaseAcceptanceTest
{
    [SkippableTheory]
    [ChannelData(ChannelType.UI, ChannelType.API)]
    [Trait("tag", "UC-001.1")]
    public async Task ShouldMarkOrderAsGiftWrapped(Channel channel)
    {
        Skip.IfNot(Environment.GetEnvironmentVariable("GH_OPTIVEM_RUN_WIP_TESTS") == "1", "Work-in-progress test; set GH_OPTIVEM_RUN_WIP_TESTS=1 to run");

        await Scenario(channel)
            .When().PlaceOrder().WithGiftWrap()
            .Then().ShouldSucceed();
    }

    [Theory]
    [ChannelData(ChannelType.UI, ChannelType.API)]
    [Trait("tag", "UC-001.2")]
    public async Task ShouldPlaceOrder(Channel channel)
    {
        await Scenario(channel)
            .When().PlaceOrder()
            .Then().ShouldSucceed();
    }
}
